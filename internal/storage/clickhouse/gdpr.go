package clickhouse

import (
	"context"
	"fmt"
)

// gdprTables hold rows of a visit: actions, visit rows (one per visit and UTC day) and ecommerce lines.
var gdprTables = []string{"events", "sessions", "ecommerce_items"}

// DeleteVisits erases the visits sessionIDs of a site (GDPR erasure, docs/privacy-and-compliance.md) from every table that
// holds visit data. Each lightweight DELETE waits until the rows are masked (lightweight_deletes_sync), so reports
// stop showing them when this returns; sessions loses every day row of the visits, so no partial aggregate of a
// visit survives. APPLY DELETED MASK then rewrites the affected parts in the background, so the rows are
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
	for _, t := range gdprTables {
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ? AND has(?, session_id)", orgID, siteID, sessionIDs); err != nil {
			return fmt.Errorf("delete visits from %s: %w", t, err)
		}
	}
	if err := db.touchDays(ctx, orgID, siteID, days); err != nil { // the daily rollup of those days is outdated
		return err
	}
	for _, t := range gdprTables {
		if err := db.Conn.Exec(ctx, "ALTER TABLE "+t+" APPLY DELETED MASK"); err != nil {
			return fmt.Errorf("purge deleted rows of %s: %w", t, err)
		}
	}
	return nil
}
