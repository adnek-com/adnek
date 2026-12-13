package clickhouse

import (
	"context"
	"fmt"

	"github.com/adnek-com/adnek/internal/sites"
)

// DeleteSiteEvents deletes every event, visit row (visits), ecommerce item, exception stack sample, heatmap row, bot hit
// and recording chunk of a site (site deletion). Lightweight DELETE:
// rows are masked at once and removed on the next merges, so reports stop counting them immediately.
// ponytail: one synchronous lightweight DELETE per site; for very large sites switch to an async mutation
// (ALTER TABLE … DELETE) or per-site partitions if this outgrows the caller's timeout.
func (db *DB) DeleteSiteEvents(ctx context.Context, orgID, siteID uint32) error {
	for _, table := range []string{"events", "visits", "ecommerce_items", "app_exception_stacks", "heatmaps", "bot_hits", "recording_chunks"} {
		if err := db.Conn.Exec(ctx, "DELETE FROM "+table+" WHERE org_id = ? AND site_id = ?", orgID, siteID); err != nil {
			return fmt.Errorf("delete site %s: %w", table, err)
		}
	}
	return db.dropRollupDays(ctx, orgID, siteID, nil) // rollup.go
}

// EventSites lists the (org, site) pairs that have events, for the retention job's orphan sweep (SEC-06). The
// events table is ordered by org_id, site_id, so this reads two small, well-compressed columns.
func (db *DB) EventSites(ctx context.Context) ([]sites.Site, error) {
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT org_id, site_id FROM events")
	if err != nil {
		return nil, fmt.Errorf("event sites: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []sites.Site
	for rows.Next() {
		var s sites.Site
		if err := rows.Scan(&s.OrgID, &s.ID); err != nil {
			return nil, fmt.Errorf("event sites: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
