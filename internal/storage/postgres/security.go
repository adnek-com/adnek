package postgres

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// Deleted-site queue (SEC-06, migration 00041): rows are added by the sites delete trigger; retention.Job drains it.

// PendingSiteDeletions returns up to 100 queued deleted sites (OrgID, ID), oldest first.
func (db *DB) PendingSiteDeletions(ctx context.Context) ([]sites.Site, error) {
	rows, err := db.q.PendingSiteDeletions(ctx)
	if err != nil {
		return nil, fmt.Errorf("pending site deletions: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = sites.Site{ID: uint32(r.SiteID), OrgID: uint32(r.OrgID)}
	}
	return out, nil
}

// FinishSiteDeletion removes a purged site from the queue (failure "") or records a failed attempt.
func (db *DB) FinishSiteDeletion(ctx context.Context, s sites.Site, failure string) error {
	oid, err := dbID(s.OrgID)
	if err != nil {
		return err
	}
	sid, err := dbID(s.ID)
	if err != nil {
		return err
	}
	if failure == "" {
		err = db.q.FinishSiteDeletion(ctx, pgdb.FinishSiteDeletionParams{OrgID: oid, SiteID: sid})
	} else {
		err = db.q.FailSiteDeletion(ctx, pgdb.FailSiteDeletionParams{OrgID: oid, SiteID: sid, LastError: clip.Bytes(failure, 500)})
	}
	if err != nil {
		return fmt.Errorf("finish site deletion: %w", err)
	}
	return nil
}

// QueueOrphanSites queues sites that have ClickHouse rows but no Postgres row, if Postgres handed out their id.
func (db *DB) QueueOrphanSites(ctx context.Context, refs []sites.Site) (int, error) {
	n := 0
	for _, s := range refs {
		oid, err1 := dbID(s.OrgID)
		sid, err2 := dbID(s.ID)
		if err1 != nil || err2 != nil {
			continue
		}
		c, err := db.q.QueueOrphanSite(ctx, pgdb.QueueOrphanSiteParams{OrgID: oid, SiteID: sid})
		if err != nil {
			return n, fmt.Errorf("queue orphan site: %w", err)
		}
		n += int(c)
	}
	return n, nil
}

// sealedColumns are the columns holding iam.Sealer values (table, id column, sealed column, owner column: the user or
// org a value is bound to, iam.SealedIn).
var sealedColumns = [][4]string{
	{"users", "id", "totp_secret_enc", "id"},
	{"sso_connections", "id", "secret_enc", "org_id"},
	{"sso_connections", "id", "saml_sp_key_enc", "org_id"},
	{"notification_channels", "id", "url_sealed", "org_id"},
	{"notification_channels", "id", "secret_sealed", "org_id"},
	{"export_destinations", "org_id", "secret_sealed", "org_id"},
}

// ResealSecrets passes every sealed value with its binding (iam.SealedIn) to reseal and stores the result when it reports a change, in one
// transaction (`adnek secrets rotate`, SEC-11). It returns how many values changed.
// ponytail: plain SQL over a fixed column list, one transaction; batch it if an instance ever has millions of them.
func (db *DB) ResealSecrets(ctx context.Context, reseal func(v []byte, binding string) ([]byte, bool, error)) (int, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n := 0
	for _, c := range sealedColumns {
		rows, err := tx.Query(ctx, "SELECT "+c[1]+", "+c[3]+", "+c[2]+" FROM "+c[0]+" WHERE "+c[2]+" IS NOT NULL FOR UPDATE")
		if err != nil {
			return n, fmt.Errorf("reseal %s.%s: %w", c[0], c[2], err)
		}
		type row struct {
			id, owner int64
			val       []byte
		}
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.owner, &r.val); err != nil {
				rows.Close()
				return n, err
			}
			todo = append(todo, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return n, err
		}
		for _, r := range todo {
			out, changed, err := reseal(r.val, iam.SealedIn(c[0]+"."+c[2], r.owner))
			if err != nil {
				return n, fmt.Errorf("reseal %s.%s id %d: %w", c[0], c[2], r.id, err)
			}
			if !changed {
				continue
			}
			if _, err := tx.Exec(ctx, "UPDATE "+c[0]+" SET "+c[2]+" = $1 WHERE "+c[1]+" = $2", out, r.id); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, tx.Commit(ctx)
}

// scopeConn sets the row-level security scope (adnek.org_id, migrations 00042 and 00044) of a pooled connection to
// the tenant of the acquiring context before every use: authz.Tenant's org, "" without one (tenant tables look
// empty), "*" for system work (authz.AllOrgs). Request work runs as the role adnek_app when the login user may use
// it, because superusers and BYPASSRLS roles skip every policy. System work (jobs, admin commands) stays the login
// role: it needs the owner's rights anyway (audit partitions are created and dropped), and "*" lets it see every
// org. The connection remembers its scope, so only a change costs a round trip.
func scopeConn(ctx context.Context, conn *pgx.Conn) (bool, error) {
	want := ""
	switch org := authz.Tenant(ctx); org {
	case 0:
	case authz.AllOrgs:
		want = "*"
	default:
		want = strconv.FormatUint(uint64(org), 10)
	}
	data := conn.PgConn().CustomData()
	if cur, set := data[tenantSetting].(string); set && cur == want {
		return true, nil
	}
	useRole, ok := data[tenantRole].(bool)
	if !ok {
		if err := conn.QueryRow(ctx, appRoleQuery).Scan(&useRole); err != nil {
			return false, fmt.Errorf("postgres: tenant role: %w", err)
		}
		data[tenantRole] = useRole
	}
	role := "none"
	if useRole && want != "*" {
		role = "adnek_app"
	}
	if _, err := conn.Exec(ctx, "SELECT set_config('"+tenantSetting+"', $1, false), set_config('role', $2, false)", want, role); err != nil {
		return false, fmt.Errorf("postgres: set tenant scope: %w", err)
	}
	data[tenantSetting] = want
	return true, nil
}

// appRoleQuery reports whether the login user may switch to adnek_app. PostgreSQL 16+ separates membership from SET
// (a role created with CREATEROLE is granted to its creator with ADMIN only); older versions know only MEMBER.
const appRoleQuery = `SELECT COALESCE((SELECT CASE WHEN current_setting('server_version_num')::int >= 160000
	THEN pg_has_role(current_user, oid, 'SET') ELSE pg_has_role(current_user, oid, 'MEMBER') END
	FROM pg_roles WHERE rolname = 'adnek_app'), false)`

// RowSecurityWarning describes how row-level security falls short on this connection's login role, "" when it is
// fully enforced: requests run as adnek_app, and adnek_system owns the pre-org functions. Without adnek_app
// (managed Postgres without CREATEROLE) the policies bind the login role itself, unless it is a superuser or has
// BYPASSRLS: then they are not enforced at all.
func (db *DB) RowSecurityWarning(ctx context.Context) (string, error) {
	var app, sys, bypass bool
	err := db.Pool.QueryRow(authz.System(ctx), appRoleQuery+`,
		NOT EXISTS (SELECT 1 FROM pg_proc WHERE pronamespace = current_schema()::regnamespace AND prosecdef
			AND pg_get_userbyid(proowner) <> 'adnek_system'),
		(SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = session_user)`).Scan(&app, &sys, &bypass)
	switch {
	case err != nil:
		return "", fmt.Errorf("postgres: row-level security status: %w", err)
	case !app && bypass:
		return "row-level security is NOT enforced: the database user is a superuser or has BYPASSRLS and cannot use the role adnek_app (create it, or connect as a user without those rights)", nil
	case !app:
		return "row-level security binds the database user itself: the role adnek_app is missing or the user may not SET ROLE to it (no CREATEROLE; create the roles and run adnek migrate, docs/install/kubernetes-helm.md)", nil
	case !sys:
		return "the pre-org lookup functions are owned by the database user: the role adnek_system is missing or not granted to it (create the roles and run adnek migrate, docs/install/kubernetes-helm.md)", nil
	}
	return "", nil
}

const (
	tenantSetting = "adnek.org_id"
	tenantRole    = "adnek.role" // CustomData: the login user may switch to adnek_app
)

// ResourceOrg returns the org of a resource addressed by id in a request path ("site", "dashboard", "segment",
// "annotation", "custom_report"), in any org: a pre-org lookup, so the request can be scoped to that
// org before it reads the resource. 0 = unknown.
func (db *DB) ResourceOrg(ctx context.Context, kind string, id int64) (uint32, error) {
	org, err := db.q.ResourceOrg(ctx, pgdb.ResourceOrgParams{Kind: kind, ID: id})
	if err != nil {
		return 0, fmt.Errorf("resource org: %w", err)
	}
	return uint32(org), nil
}

// scopeTx scopes the rest of tx to org ("*" = every org), transaction-local: for writes the request could not be
// scoped to beforehand (the rows of an org created in the same transaction, instance setup).
// The pooled connection's own scope (scopeConn) is back after the transaction.
func scopeTx(ctx context.Context, tx pgx.Tx, org string) error {
	if _, err := tx.Exec(ctx, "SELECT set_config('"+tenantSetting+"', $1, true)", org); err != nil {
		return fmt.Errorf("postgres: scope transaction: %w", err)
	}
	return nil
}

// ownCredentials lets a query keyed by the authenticated user's id reach that user's personal tokens and OAuth grants
// in every org (list them on /me, revoke one, revoke the recent ones after a password reset). Only for queries that
// filter by that user id: the rows are the user's own, the org is not what selects them.
func ownCredentials(ctx context.Context) context.Context { return authz.System(ctx) }
