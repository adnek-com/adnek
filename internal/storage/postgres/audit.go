package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

var _ audit.Store = (*DB)(nil)

// InsertAuditEvent appends one audit event (§4.8).
func (db *DB) InsertAuditEvent(ctx context.Context, e audit.Event) error {
	details := []byte("{}")
	if len(e.Details) > 0 {
		b, err := json.Marshal(e.Details)
		if err != nil {
			return err
		}
		details = b
	}
	p := pgdb.InsertAuditEventParams{
		ActorType: e.ActorType, ActorID: nullID(e.ActorID), ActorLabel: e.ActorLabel, CredentialType: nullText(e.CredentialType),
		CredentialID: nullID(e.CredentialID), OauthClientID: nullText(e.OAuthClientID), Action: e.Action,
		TargetType: nullText(e.TargetType), TargetID: nullText(e.TargetID), Outcome: e.Outcome, UserAgent: nullText(e.UserAgent),
		RequestID: nullText(e.RequestID), Details: details,
	}
	if oid, err := dbID(e.OrgID); err == nil && e.OrgID != 0 {
		p.OrgID = pgtype.Int4{Int32: oid, Valid: true}
	}
	if sid, err := dbID(e.SiteID); err == nil && e.SiteID != 0 {
		p.SiteID = pgtype.Int4{Int32: sid, Valid: true}
	}
	if e.IP.IsValid() {
		p.Ip = nullText(e.IP.Unmap().String())
	}
	return iamErr("insert audit event", db.q.InsertAuditEvent(ctx, p))
}

// likeEscaper makes a user's search text literal inside ILIKE (backslash is Postgres' default escape).
var likeEscaper = strings.NewReplacer(`\`, `\`, `%`, `\%`, `_`, `\_`)

// ListAuditEvents returns one page of an org's audit log, newest first (§6.5). Rows of other orgs and
// instance-level rows (org_id NULL) are never returned. With f.AllOrgs (instance admins, §11.1) it reads every org
// and the instance-level rows, narrowed to f.OrgID when set.
func (db *DB) ListAuditEvents(ctx context.Context, f audit.Filter) ([]audit.Record, error) {
	oid, err := dbID(f.OrgID)
	if err != nil || (f.OrgID == 0 && !f.AllOrgs) {
		return nil, nil
	}
	if f.AllOrgs { // the instance-wide log (instance admins only, api.requireInstance): every org and instance events
		ctx = authz.System(ctx)
	}
	p := pgdb.ListAuditEventsParams{
		FromAt: f.From, ToAt: f.To,
		ActorType: nullText(f.ActorType), ActorID: nullID(f.ActorID), TokenID: nullID(f.TokenID), GrantID: nullID(f.GrantID),
		Action: nullText(f.ActionPrefix), TargetType: nullText(f.TargetType), TargetID: nullText(f.TargetID),
		Outcomes: f.Outcomes, RowLimit: int32(min(max(f.Limit, 1), 1000)), //nolint:gosec // clamped
	}
	if f.OrgID != 0 {
		p.OrgID = pgtype.Int4{Int32: oid, Valid: true}
	}
	if f.Actor != "" {
		p.Actor = nullText("%" + likeEscaper.Replace(f.Actor) + "%")
	}
	if f.SiteID != 0 {
		sid, err := dbID(f.SiteID)
		if err != nil {
			return nil, nil
		}
		p.SiteID = pgtype.Int4{Int32: sid, Valid: true}
	}
	if !f.BeforeAt.IsZero() {
		at := f.BeforeAt
		p.BeforeAt, p.BeforeID = &at, pgtype.Int8{Int64: f.BeforeID, Valid: true}
	}
	var rows []pgdb.ListAuditEventsRow
	if f.AllOrgs {
		var inst []pgdb.ListInstanceAuditEventsRow
		inst, err = db.q.ListInstanceAuditEvents(ctx, pgdb.ListInstanceAuditEventsParams(p))
		for _, r := range inst {
			rows = append(rows, pgdb.ListAuditEventsRow(r))
		}
	} else {
		rows, err = db.q.ListAuditEvents(ctx, p)
	}
	if err != nil {
		return nil, fmt.Errorf("list audit events: %w", err)
	}
	out := make([]audit.Record, len(rows))
	for i, r := range rows {
		out[i] = audit.Record{ID: r.ID, OccurredAt: r.OccurredAt, IP: r.Ip, ActorName: r.ActorName, OrgName: r.OrgName, Event: audit.Event{
			OrgID: uint32(max(r.OrgID, 0)), ActorType: r.ActorType, ActorID: r.ActorID, ActorLabel: r.ActorLabel, CredentialType: r.CredentialType, //nolint:gosec // ids are positive
			CredentialID: r.CredentialID, OAuthClientID: r.OauthClientID, Action: r.Action, TargetType: r.TargetType,
			TargetID: r.TargetID, SiteID: uint32(max(r.SiteID, 0)), Outcome: r.Outcome, UserAgent: r.UserAgent, //nolint:gosec // identity ids are positive
			RequestID: r.RequestID,
		}}
		if len(r.Details) > 2 {
			if err := json.Unmarshal(r.Details, &out[i].Details); err != nil {
				return nil, fmt.Errorf("audit event %d details: %w", r.ID, err)
			}
		}
	}
	return out, nil
}

// CountByCredential counts org orgID's audit events of action per credential type ("" for none) since each of since:
// n[type][i] is the count since since[i]. An index range scan (audit_events_org_action_idx) over the oldest window.
func (db *DB) CountByCredential(ctx context.Context, orgID uint32, action string, since ...time.Time) (map[string][]int64, error) {
	oid, err := dbID(orgID)
	if err != nil || len(since) == 0 {
		return map[string][]int64{}, err
	}
	rows, err := db.Pool.Query(ctx, `SELECT coalesce(e.credential_type, ''), s.i::int, count(*)
		FROM audit_events e JOIN unnest($3::timestamptz[]) WITH ORDINALITY s(at, i) ON e.occurred_at >= s.at
		WHERE e.org_id = $1 AND e.action = $2 AND e.occurred_at >= $4 GROUP BY 1, 2`, oid, action, since, slices.MinFunc(since, time.Time.Compare))
	if err != nil {
		return nil, fmt.Errorf("count audit events: %w", err)
	}
	out := map[string][]int64{}
	var cred string
	var i int
	var n int64
	_, err = pgx.ForEachRow(rows, []any{&cred, &i, &n}, func() error {
		if out[cred] == nil {
			out[cred] = make([]int64, len(since))
		}
		if i >= 1 && i <= len(since) {
			out[cred][i-1] = n
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("count audit events: %w", err)
	}
	return out, nil
}

// AuditOrgs lists every org by name, for the instance-wide audit view's filter (instance admins only).
func (db *DB) AuditOrgs(ctx context.Context) ([]audit.Org, error) {
	rows, err := db.q.ListOrgNames(ctx)
	if err != nil {
		return nil, fmt.Errorf("list orgs: %w", err)
	}
	out := make([]audit.Org, len(rows))
	for i, r := range rows {
		out[i] = audit.Org{ID: uint32(max(r.ID, 0)), Name: r.Name} //nolint:gosec // serial ids are positive
	}
	return out, nil
}

// SetInstanceAdmin grants or revokes users.is_instance_admin (CLI only). iam.ErrNotFound when the user is gone.
func (db *DB) SetInstanceAdmin(ctx context.Context, userID int64, admin bool) error {
	n, err := db.q.SetUserInstanceAdmin(ctx, pgdb.SetUserInstanceAdminParams{Admin: admin, ID: userID})
	if err == nil && n == 0 {
		return iam.ErrNotFound
	}
	return iamErr("set instance admin", err)
}

// auditPartition matches the names audit_ensure_partitions gives the monthly partitions.
var auditPartition = regexp.MustCompile(`^audit_events_(\d{4})(\d{2})$`)

// PurgeAuditEvents removes audit rows past retention (§4.8). A monthly partition that ends at or before longCutoff,
// or before cutoff without a row whose action starts with one of keep, is dropped whole; then a DELETE removes the
// remaining rows before longCutoff and the rows before cutoff that are not kept longer. Each DROP waits at most 5 s
// for its lock (inserts into the current month are never blocked longer); a skipped one is retried the next day.
func (db *DB) PurgeAuditEvents(ctx context.Context, cutoff, longCutoff time.Time, keep []string) (dropped int, deleted int64, err error) {
	rows, err := db.Pool.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'audit_events'::regclass ORDER BY 1`)
	if err != nil {
		return 0, 0, fmt.Errorf("audit partitions: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, 0, fmt.Errorf("audit partitions: %w", err)
	}
	patterns := make([]string, len(keep))
	for i, k := range keep {
		patterns[i] = likeEscaper.Replace(k) + "%"
	}
	for _, name := range names {
		m := auditPartition.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		end := time.Date(y, time.Month(mo)+1, 1, 0, 0, 0, 0, time.UTC)
		if end.After(cutoff) {
			continue
		}
		table := pgx.Identifier{name}.Sanitize()
		if end.After(longCutoff) {
			var kept bool
			if err := db.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE action LIKE ANY($1))`, patterns).Scan(&kept); err != nil {
				return dropped, 0, fmt.Errorf("audit partition %s: %w", name, err)
			}
			if kept {
				continue // the DELETE below thins it out
			}
		}
		err := pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `DROP TABLE `+table)
			return err
		})
		if err != nil {
			return dropped, 0, fmt.Errorf("drop audit partition %s: %w", name, err)
		}
		dropped++
	}
	// ponytail: one DELETE; after the first run it only meets a day's worth of rows. Batch it if a first run on a
	// large log holds locks too long.
	tag, err := db.Pool.Exec(ctx, `DELETE FROM audit_events WHERE occurred_at < $1
		OR (occurred_at < $2 AND NOT action LIKE ANY($3))`, longCutoff, cutoff, patterns)
	if err != nil {
		return dropped, 0, fmt.Errorf("purge audit events: %w", err)
	}
	return dropped, tag.RowsAffected(), nil
}

// TruncateAuditIPs keeps only the /24 or /48 of audit IPs recorded before cutoff.
func (db *DB) TruncateAuditIPs(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := db.q.TruncateAuditIPs(ctx, cutoff)
	return n, iamErr("truncate audit ips", err)
}
