package clickhouse

import (
	"context"
	"fmt"
	"time"
)

// DeleteEventsBefore deletes a site's events with ts < before, its visit rows (sessions) starting before it, its
// ecommerce items (ecommerce_items) and exception stack samples (app_exception_stacks) before it, and returns how many events matched.
// It counts first (cheap on the sorting key) and skips the DELETE when nothing matches, so the daily
// retention run creates no mutation for sites without old data.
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
	if err := db.Conn.Exec(ctx, "DELETE"+where, orgID, siteID, before); err != nil {
		return 0, fmt.Errorf("delete old events: %w", err)
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM sessions WHERE org_id = ? AND site_id = ? AND start < ?", orgID, siteID, before); err != nil {
		return 0, fmt.Errorf("delete old sessions: %w", err)
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM ecommerce_items WHERE org_id = ? AND site_id = ? AND ts < ?", orgID, siteID, before); err != nil {
		return 0, fmt.Errorf("delete old ecommerce items: %w", err)
	}
	if err := db.Conn.Exec(ctx, "DELETE FROM app_exception_stacks WHERE org_id = ? AND site_id = ? AND ts < ?", orgID, siteID, before); err != nil {
		return 0, fmt.Errorf("delete old exception stacks: %w", err)
	}
	if err := db.dropRollupDays(ctx, orgID, siteID, &before); err != nil { // rollup.go
		return 0, err
	}
	return n, nil
}
