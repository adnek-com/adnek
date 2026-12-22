package clickhouse

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// gdprTables hold rows of a visit: actions, visit rows (one per visit and UTC day), ecommerce lines and session
// recording chunks (their objects in object storage go first: recordings.Eraser).
var gdprTables = []string{"events", "visits", "ecommerce_items", "recording_chunks"}

// DeleteVisits erases the visits sessionIDs of a site (GDPR erasure, docs/privacy-and-compliance.md) from every table
// that holds visit data, the visitless events that joined no visit (session_id 0, event ids: exceptions, views, forms,
// media, with the line items of product views), and the stack samples of their exception groups or of the visitors
// visitorIDs (deleteStacksOf). Each lightweight DELETE waits until the
// rows are masked (lightweight_deletes_sync), so reports stop showing them when this returns; visits loses every day
// row of the visits, so no partial aggregate of a visit survives. APPLY DELETED MASK then rewrites the affected parts
// in the background, so the rows are physically gone soon instead of at some later merge (old partitions may never
// merge again).
// ponytail: synchronous in the request; a very large table can take minutes per DELETE. Upgrade path: a
// gdpr_requests queue drained by the worker with status tracking.
func (db *DB) DeleteVisits(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, visitless []uuid.UUID, visitorIDs []uint64) error {
	if len(sessionIDs) == 0 && len(visitless) == 0 {
		return nil
	}
	ids := make([]string, len(visitless))
	for i, id := range visitless {
		ids[i] = id.String()
	}
	var days []time.Time // visitless exceptions are in no visit row, so no daily rollup changes for them
	if len(sessionIDs) > 0 {
		var err error
		if days, err = db.eventDays(ctx, orgID, siteID, sessionIDs); err != nil { // rollup.go
			return err
		}
	}
	tables := gdprTables
	if stacks, err := db.deleteStacksOf(ctx, orgID, siteID, sessionIDs, ids, visitorIDs); err != nil {
		return err
	} else if stacks {
		tables = append(slices.Clone(tables), "app_exception_stacks")
	}
	for _, t := range []string{"events", "ecommerce_items"} { // visitless product views have line items
		if len(ids) == 0 {
			break
		}
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ? AND session_id = 0"+
			" AND has(arrayMap(x -> toUUID(x), ?), event_id)", orgID, siteID, ids); err != nil {
			return fmt.Errorf("delete visitless events from %s: %w", t, err)
		}
	}
	for _, t := range gdprTables {
		if len(sessionIDs) == 0 {
			break
		}
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ? AND has(?, session_id)", orgID, siteID, sessionIDs); err != nil {
			return fmt.Errorf("delete visits from %s: %w", t, err)
		}
	}
	if err := db.touchDays(ctx, orgID, siteID, days); err != nil { // the daily rollup of those days is outdated
		return err
	}
	if len(days) > 0 { // no older rollup generation may keep the visitors' uniq states on disk (rollup.go)
		if err := db.forgetRollupDays(ctx, orgID, siteID, days); err != nil {
			return err
		}
		tables = append(slices.Clone(tables), "rollup_days")
	}
	for _, t := range tables {
		if err := db.Conn.Exec(ctx, "ALTER TABLE "+t+" APPLY DELETED MASK"); err != nil {
			return fmt.Errorf("purge deleted rows of %s: %w", t, err)
		}
	}
	return nil
}

// deleteStacksOf deletes the stack samples (app_exception_stacks) of the exception groups and app versions the
// erased exceptions belong to (visits sessionIDs, visitless event ids), and every sample whose latest exception came
// from one of visitorIDs (ClickHouse 00031), before the events go (a rerun after a failure still finds them). The
// sample of a group is its latest stack, which may come from an erased visit: it goes even when other visits share the
// group, and the group's next exception stores a new one. It reports whether it ran a DELETE.
func (db *DB) deleteStacksOf(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, visitless []string, visitorIDs []uint64) (bool, error) {
	cond, args := subjectRows(sessionIDs, visitless)
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT props['fingerprint'], app_version FROM events"+
		" WHERE org_id = ? AND site_id = ? AND type = 'exception' AND "+cond, append([]any{orgID, siteID}, args...)...)
	if err != nil {
		return false, fmt.Errorf("exception groups of visits: %w", err)
	}
	defer rows.Close()
	var fps, versions []string
	for rows.Next() {
		var fp, v string
		if err := rows.Scan(&fp, &v); err != nil {
			return false, fmt.Errorf("exception groups of visits: scan: %w", err)
		}
		fps, versions = append(fps, fp), append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	visitors := slices.DeleteFunc(slices.Clone(visitorIDs), func(v uint64) bool { return v == 0 }) // 0: unknown, never a person
	if len(fps) == 0 && len(visitors) == 0 {
		return false, nil
	}
	var conds []string
	args = []any{orgID, siteID}
	if len(fps) > 0 {
		conds, args = append(conds, "has(arrayZip(?, ?), (fingerprint, app_version))"), append(args, fps, versions)
	}
	if len(visitors) > 0 {
		conds, args = append(conds, "has(?, visitor_id)"), append(args, visitors)
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM app_exception_stacks WHERE org_id = ? AND site_id = ? AND ("+strings.Join(conds, " OR ")+")", args...); err != nil {
		return false, fmt.Errorf("delete exception stacks of visits: %w", err)
	}
	return true, nil
}

// subjectRows is the condition on events rows of the visits sessionIDs and the visitless exceptions ids (at least one
// of them is not empty).
func subjectRows(sessionIDs []uint64, visitless []string) (string, []any) {
	var conds []string
	var args []any
	if len(sessionIDs) > 0 {
		conds, args = append(conds, "has(?, session_id)"), append(args, sessionIDs)
	}
	if len(visitless) > 0 {
		conds, args = append(conds, "session_id = 0 AND has(arrayMap(x -> toUUID(x), ?), event_id)"), append(args, visitless)
	}
	return "(" + strings.Join(conds, " OR ") + ")", args
}
