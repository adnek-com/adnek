package postgres

import (
	"bytes"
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

// verifyChainSQL walks one audit hash chain (migration 00139) in a single statement, so the events and the head come
// from one snapshot. %s selects the chain's events. Missing events (a gap in seq, at the start or at the end) are a
// purge, not a break, when none lies above the highest seq the retention purge removed (purged_seq); the caller also
// checks that no more events are missing than the purge removed (purged). The hash comparison covers each event's
// own fields; the prev_hash comparison the order and completeness.
const verifyChainSQL = `WITH h AS (SELECT seq, hash, purged_seq, purged FROM audit_chain_heads WHERE org_id = $1),
r AS (
	SELECT e.id, e.occurred_at, e.seq, e.prev_hash, e.hash,
		e.hash IS NOT DISTINCT FROM adnek_audit_hash(e.prev_hash, e.seq, e.id, e.occurred_at, e.org_id, e.actor_type,
			e.actor_id, e.actor_label, e.credential_type, e.credential_id, e.oauth_client_id, e.action, e.target_type,
			e.target_id, e.site_id, e.outcome, e.ip, e.user_agent, e.request_id, e.details) AS sealed,
		lag(e.seq) OVER w AS p_seq, lag(e.hash) OVER w AS p_hash
	FROM audit_events e WHERE %s AND e.seq IS NOT NULL
	WINDOW w AS (ORDER BY e.seq)
),
c AS (
	SELECT r.*, r.seq - 1 > COALESCE(r.p_seq, 0) AS gap, CASE
		WHEN NOT r.sealed THEN 'altered'
		WHEN r.p_seq IS NULL AND r.seq = 1 AND r.prev_hash <> decode(repeat('00', 32), 'hex') THEN 'unlinked'
		WHEN r.p_seq >= r.seq THEN 'unlinked'
		WHEN r.p_seq = r.seq - 1 AND r.prev_hash <> r.p_hash THEN 'unlinked'
		WHEN r.seq - 1 > COALESCE(r.p_seq, 0) AND r.seq - 1 > COALESCE((SELECT purged_seq FROM h), 0) THEN 'missing'
	END AS reason
	FROM r
)
SELECT (SELECT count(*) FROM c), COALESCE((SELECT max(seq) FROM c), 0), (SELECT hash FROM c ORDER BY seq DESC, id DESC LIMIT 1),
	COALESCE(h.seq, 0), h.hash, COALESCE(h.purged_seq, 0), COALESCE(h.purged, 0),
	b.seq, b.id, b.occurred_at, b.reason, g.seq, g.id, g.occurred_at
FROM (SELECT 1) one LEFT JOIN h ON true
LEFT JOIN LATERAL (SELECT seq, id, occurred_at, reason FROM c WHERE reason IS NOT NULL ORDER BY seq, id LIMIT 1) b ON true
LEFT JOIN LATERAL (SELECT seq, id, occurred_at FROM c WHERE gap ORDER BY seq, id LIMIT 1) g ON true`

// VerifyAuditChain checks the hash chain of org orgID's audit events, 0 for the instance-level events, and returns
// its first break (audit.ChainStatus.Break), if any.
func (db *DB) VerifyAuditChain(ctx context.Context, orgID uint32) (audit.ChainStatus, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return audit.ChainStatus{}, err
	}
	where := "e.org_id = $1"
	if orgID == 0 {
		ctx, where = authz.System(ctx), "e.org_id IS NULL AND $1 = 0"
	}
	var (
		st                               audit.ChainStatus
		last, headSeq, purgedSeq, purged int64
		lastHash, head                   []byte
		bSeq, bID, gSeq, gID             pgtype.Int8
		bAt, gAt                         pgtype.Timestamptz
		bReason                          pgtype.Text
	)
	err = db.Pool.QueryRow(ctx, fmt.Sprintf(verifyChainSQL, where), oid).
		Scan(&st.Events, &last, &lastHash, &headSeq, &head, &purgedSeq, &purged, &bSeq, &bID, &bAt, &bReason, &gSeq, &gID, &gAt)
	if err != nil {
		return st, fmt.Errorf("verify audit chain %d: %w", orgID, err)
	}
	st.Chains, st.LastSeq, st.Head = 1, headSeq, head
	brk := func(seq, id int64, at time.Time, reason string) *audit.ChainBreak {
		return &audit.ChainBreak{OrgID: orgID, Seq: seq, EventID: id, OccurredAt: at, Reason: reason}
	}
	switch {
	case bReason.Valid:
		st.Break = brk(bSeq.Int64, bID.Int64, bAt.Time, bReason.String)
	case last > headSeq:
		st.Break = brk(headSeq+1, 0, time.Time{}, audit.BreakUnlinked) // beyond the head
	case last < headSeq && headSeq > purgedSeq:
		st.Break = brk(last+1, 0, time.Time{}, audit.BreakTruncated)
	case last == headSeq && last > 0 && !bytes.Equal(lastHash, head):
		st.Break = brk(last, 0, time.Time{}, audit.BreakAltered)
	case headSeq-st.Events != purged:
		// More events are missing than the purge removed, all of them below purged_seq: a long-kept event the purge
		// left was deleted. Reported at the first gap, where it may lie (or at the end).
		switch {
		case gSeq.Valid:
			st.Break = brk(gSeq.Int64, gID.Int64, gAt.Time, audit.BreakMissing)
		case last < headSeq:
			st.Break = brk(last+1, 0, time.Time{}, audit.BreakTruncated)
		default:
			st.Break = brk(headSeq, 0, time.Time{}, audit.BreakMissing)
		}
	}
	return st, nil
}

// AuditChainOrgs lists the orgs that have an audit hash chain, 0 for the instance-level one (system work: every org).
func (db *DB) AuditChainOrgs(ctx context.Context) ([]uint32, error) {
	rows, err := db.Pool.Query(authz.System(ctx), `SELECT org_id FROM audit_chain_heads ORDER BY org_id`)
	if err != nil {
		return nil, fmt.Errorf("audit chains: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	if err != nil {
		return nil, fmt.Errorf("audit chains: %w", err)
	}
	out := make([]uint32, len(ids))
	for i, id := range ids {
		out[i] = uint32(max(id, 0)) //nolint:gosec // org ids are positive
	}
	return out, nil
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

// markPurgedSQL records on each chain head (migration 00139) what a purge removed: per chain $1 the highest seq $2 and
// the number $3 of chained events. In the transaction that removes them, so the verifier accepts exactly those gaps.
const markPurgedSQL = `UPDATE audit_chain_heads h SET purged_seq = GREATEST(h.purged_seq, p.s), purged = h.purged + p.n
	FROM unnest($1::int[], $2::bigint[], $3::bigint[]) p(k, s, n) WHERE h.org_id = p.k`

// PurgeAuditEvents removes audit rows past retention (§4.8). A monthly partition that ends at or before longCutoff,
// or before cutoff without a row whose action starts with one of keep, is dropped whole; then a DELETE removes the
// remaining rows before longCutoff and the rows before cutoff that are not kept longer. Each DROP waits at most 5 s
// for its lock (inserts into the current month are never blocked longer); a skipped one is retried the next day.
// Either records what it removed from the hash chains in its own transaction (markPurgedSQL).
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
			// Counted before the DROP, recorded after it: the DROP first waits for the open inserts, which hold their
			// chain head, so marking the heads first could deadlock with them.
			var k []int32
			var s, n []int64
			if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(k), '{}'), COALESCE(array_agg(s), '{}'), COALESCE(array_agg(n), '{}')
				FROM (SELECT COALESCE(org_id, 0) k, max(seq) s, count(*) n FROM `+table+` WHERE seq IS NOT NULL GROUP BY 1) a`).
				Scan(&k, &s, &n); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DROP TABLE `+table); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, markPurgedSQL, k, s, n)
			return err
		})
		if err != nil {
			return dropped, 0, fmt.Errorf("drop audit partition %s: %w", name, err)
		}
		dropped++
	}
	// ponytail: one DELETE; after the first run it only meets a day's worth of rows. Batch it if a first run on a
	// large log holds locks too long.
	err = db.Pool.QueryRow(ctx, `WITH d AS (
			DELETE FROM audit_events WHERE occurred_at < $1 OR (occurred_at < $2 AND NOT action LIKE ANY($3)) RETURNING org_id, seq
		), p AS (SELECT COALESCE(org_id, 0) k, max(seq) s, count(*) n FROM d WHERE seq IS NOT NULL GROUP BY 1),
		u AS (UPDATE audit_chain_heads h SET purged_seq = GREATEST(h.purged_seq, p.s), purged = h.purged + p.n FROM p WHERE h.org_id = p.k)
		SELECT count(*) FROM d`, longCutoff, cutoff, patterns).Scan(&deleted)
	if err != nil {
		return dropped, 0, fmt.Errorf("purge audit events: %w", err)
	}
	return dropped, deleted, nil
}

// TruncateAuditIPs keeps only the /24 or /48 of audit IPs recorded before cutoff.
func (db *DB) TruncateAuditIPs(ctx context.Context, cutoff time.Time) (int64, error) {
	n, err := db.q.TruncateAuditIPs(ctx, cutoff)
	return n, iamErr("truncate audit ips", err)
}
