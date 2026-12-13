package clickhouse

import (
	"context"
	"fmt"
	"time"
)

// DeleteEventsBefore deletes a site's events with ts < before, its visit rows (visits) starting before it, its
// ecommerce items (ecommerce_items) and exception stack samples (app_exception_stacks) and bot hits (bot_hits) before it, and returns how many events matched.
// It counts the old events first (cheap on the sorting key) and skips the DELETEs when none match, so the daily
// retention run creates no mutation for sites without old data. The events go after the rows derived from them: a
// DELETE that fails leaves old events behind, so the next run does not skip the tables that still hold old rows.
// ponytail: lightweight DELETE (rows are masked now, removed on merge) is fine at MVP scale; the upgrade
// path is per-site partitioning or a per-row TTL column (ts + retention) when deletes get heavy.
func (db *DB) DeleteEventsBefore(ctx context.Context, orgID, siteID uint32, before time.Time) (uint64, error) {
	const where = " FROM events WHERE org_id = ? AND site_id = ? AND ts < ?"
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count()"+where, orgID, siteID, before).Scan(&n); err != nil {
		return 0, fmt.Errorf("count old events: %w", err)
	}
	if n == 0 {
		return 0, nil
	}
	for _, d := range []struct{ table, ts string }{{"visits", "start"}, {"ecommerce_items", "ts"}, {"app_exception_stacks", "ts"}, {"heatmaps", "hour"}, {"bot_hits", "ts"}, {"recording_chunks", "ts"}} {
		if err := db.Conn.Exec(ctx, "DELETE FROM "+d.table+" WHERE org_id = ? AND site_id = ? AND "+d.ts+" < ?", orgID, siteID, before); err != nil {
			return 0, fmt.Errorf("delete old rows of %s: %w", d.table, err)
		}
	}
	if err := db.Conn.Exec(ctx, "DELETE"+where, orgID, siteID, before); err != nil {
		return 0, fmt.Errorf("delete old events: %w", err)
	}
	if err := db.dropRollupDays(ctx, orgID, siteID, &before); err != nil { // rollup.go
		return 0, err
	}
	return n, nil
}
