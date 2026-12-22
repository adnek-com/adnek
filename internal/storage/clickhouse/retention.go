package clickhouse

import (
	"context"
	"fmt"
	"time"
)

// siteTables are the tables with rows per (org_id, site_id) and their time column: the rows derived from events
// first, events last, so a DELETE that fails leaves the events (and the derived rows) for the next run.
var siteTables = []struct{ table, ts string }{
	{"visits", "start"}, {"ecommerce_items", "ts"}, {"app_exception_stacks", "ts"}, {"heatmaps", "hour"},
	{"bot_hits", "ts"}, {"recording_chunks", "ts"}, {"events", "ts"},
}

// DeleteEventsBefore deletes a site's rows before before from every table of siteTables (visits by their start) and
// returns how many events matched. Each table counts its own old rows first (cheap on the sorting key) and is skipped
// when none match, so the daily retention run creates no mutation for tables without old data, and a site whose
// events are gone (or that only has bot hits) still loses its old rows in the other tables.
// ponytail: lightweight DELETE (rows are masked now, removed on merge) is fine at MVP scale; the upgrade
// path is per-site partitioning or a per-row TTL column (ts + retention) when deletes get heavy.
func (db *DB) DeleteEventsBefore(ctx context.Context, orgID, siteID uint32, before time.Time) (uint64, error) {
	var events uint64
	for _, d := range siteTables {
		where := " FROM " + d.table + " WHERE org_id = ? AND site_id = ? AND " + d.ts + " < ?"
		var n uint64
		if err := db.Conn.QueryRow(ctx, "SELECT count()"+where, orgID, siteID, before).Scan(&n); err != nil {
			return 0, fmt.Errorf("count old rows of %s: %w", d.table, err)
		}
		if n == 0 {
			continue
		}
		if err := db.Conn.Exec(ctx, "DELETE"+where, orgID, siteID, before); err != nil {
			return 0, fmt.Errorf("delete old rows of %s: %w", d.table, err)
		}
		if d.table == "events" {
			events = n
			if err := db.dropRollupDays(ctx, orgID, siteID, &before); err != nil { // rollup.go
				return 0, err
			}
		}
	}
	return events, nil
}
