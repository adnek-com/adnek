package postgres

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/authz"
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
		if len(failure) > 500 {
			failure = failure[:500]
		}
		err = db.q.FailSiteDeletion(ctx, pgdb.FailSiteDeletionParams{OrgID: oid, SiteID: sid, LastError: failure})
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

// sealedColumns are the columns holding iam.Sealer values (table, id column, sealed column).
var sealedColumns = [][3]string{
	{"users", "id", "totp_secret_enc"},
	{"sso_connections", "id", "secret_enc"},
	{"sso_connections", "id", "saml_sp_key_enc"},
	{"notification_channels", "id", "url_sealed"},
	{"notification_channels", "id", "secret_sealed"},
}

// ResealSecrets passes every sealed value to reseal and stores the result when it reports a change, in one
// transaction (`adnek secrets rotate`, SEC-11). It returns how many values changed.
// ponytail: plain SQL over a fixed column list, one transaction; batch it if an instance ever has millions of them.
func (db *DB) ResealSecrets(ctx context.Context, reseal func([]byte) ([]byte, bool, error)) (int, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n := 0
	for _, c := range sealedColumns {
		rows, err := tx.Query(ctx, "SELECT "+c[1]+", "+c[2]+" FROM "+c[0]+" WHERE "+c[2]+" IS NOT NULL FOR UPDATE")
		if err != nil {
			return n, fmt.Errorf("reseal %s.%s: %w", c[0], c[2], err)
		}
		type row struct {
			id  int64
			val []byte
		}
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.val); err != nil {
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
			out, changed, err := reseal(r.val)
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

// scopeConn sets the row-level security scope (adnek.org_id, migration 00042) of a pooled connection to the tenant
// of the acquiring context (authz.Tenant; "" = unscoped) before every use. Scoped work also runs as the role
// adnek_app when the login user may use it, because superusers skip every policy. The connection remembers its
// scope, so only a change costs a round trip.
func scopeConn(ctx context.Context, conn *pgx.Conn) (bool, error) {
	want := ""
	if org := authz.Tenant(ctx); org != 0 {
		want = strconv.FormatUint(uint64(org), 10)
	}
	data := conn.PgConn().CustomData()
	if cur, _ := data[tenantSetting].(string); cur == want {
		return true, nil
	}
	useRole, ok := data[tenantRole].(bool)
	if !ok {
		if err := conn.QueryRow(ctx, `SELECT COALESCE((SELECT pg_has_role(current_user, oid, 'MEMBER') FROM pg_roles
			WHERE rolname = 'adnek_app'), false)`).Scan(&useRole); err != nil {
			return false, fmt.Errorf("postgres: tenant role: %w", err)
		}
		data[tenantRole] = useRole
	}
	role := "none"
	if useRole && want != "" {
		role = "adnek_app"
	}
	if _, err := conn.Exec(ctx, "SELECT set_config('"+tenantSetting+"', $1, false), set_config('role', $2, false)", want, role); err != nil {
		return false, fmt.Errorf("postgres: set tenant scope: %w", err)
	}
	data[tenantSetting] = want
	return true, nil
}

// global lifts the row-level security scope for lookups that must see every org by design (a user's memberships
// across orgs, which org verified a domain). Keep it to such cross-org existence checks: a scoped query that hides
// another org's row would turn "taken elsewhere" into "free".
func global(ctx context.Context) context.Context { return authz.WithTenant(ctx, 0) }

const (
	tenantSetting = "adnek.org_id"
	tenantRole    = "adnek.role" // CustomData: the login user may switch to adnek_app
)
