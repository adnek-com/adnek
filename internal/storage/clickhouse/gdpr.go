package clickhouse

import (
	"context"
	"fmt"
	"slices"
)

// gdprTables hold rows of a visit: actions, visit rows (one per visit and UTC day), ecommerce lines and session
// recording chunks (their objects in object storage go first: recordings.Eraser).
var gdprTables = []string{"events", "visits", "ecommerce_items", "recording_chunks"}

// DeleteVisits erases the visits sessionIDs of a site (GDPR erasure, docs/privacy-and-compliance.md) from every table
// that holds visit data, and the stack samples of their exception groups (deleteStacksOf). Each lightweight DELETE
// waits until the rows are masked (lightweight_deletes_sync), so reports stop showing them when this returns; visits
// loses every day row of the visits, so no partial aggregate of a visit survives. APPLY DELETED MASK then rewrites the affected parts in the background, so the rows are
// physically gone soon instead of at some later merge (old partitions may never merge again).
// ponytail: synchronous in the request; a very large table can take minutes per DELETE. Upgrade path: a
// gdpr_requests queue drained by the worker with status tracking.
func (db *DB) DeleteVisits(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64) error {
	if len(sessionIDs) == 0 {
		return nil
	}
	days, err := db.eventDays(ctx, orgID, siteID, sessionIDs) // rollup.go
	if err != nil {
		return err
	}
	tables := gdprTables
	if stacks, err := db.deleteStacksOf(ctx, orgID, siteID, sessionIDs); err != nil {
		return err
	} else if stacks {
		tables = append(slices.Clone(tables), "app_exception_stacks")
	}
	for _, t := range gdprTables {
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ? AND has(?, session_id)", orgID, siteID, sessionIDs); err != nil {
			return fmt.Errorf("delete visits from %s: %w", t, err)
		}
	}
	if err := db.touchDays(ctx, orgID, siteID, days); err != nil { // the daily rollup of those days is outdated
		return err
	}
	for _, t := range tables {
		if err := db.Conn.Exec(ctx, "ALTER TABLE "+t+" APPLY DELETED MASK"); err != nil {
			return fmt.Errorf("purge deleted rows of %s: %w", t, err)
		}
	}
	return nil
}

// deleteStacksOf deletes the stack samples (app_exception_stacks) of the exception groups and app versions the
// visits' exceptions belong to, before their events go (a rerun after a failure still finds them). The sample of a
// group is its latest stack, which may come from an erased visit: it goes even when other visits share the group,
// and the group's next exception stores a new one. It reports whether rows were deleted.
func (db *DB) deleteStacksOf(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64) (bool, error) {
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT props['fingerprint'], app_version FROM events"+
		" WHERE org_id = ? AND site_id = ? AND type = 'exception' AND has(?, session_id)", orgID, siteID, sessionIDs)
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
	if err := rows.Err(); err != nil || len(fps) == 0 {
		return false, err
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM app_exception_stacks WHERE org_id = ? AND site_id = ?"+
		" AND has(arrayZip(?, ?), (fingerprint, app_version))", orgID, siteID, fps, versions); err != nil {
		return false, fmt.Errorf("delete exception stacks of visits: %w", err)
	}
	return true, nil
}
