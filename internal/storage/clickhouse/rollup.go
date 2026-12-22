package clickhouse

import (
	"context"
	"fmt"
	"time"
)

// Deletes and the daily rollups (migrations 00009/00010, semantic/rollup.go): a rollup day is read only while its
// change token in event_days is current, and lightweight deletes do not run materialized views. So every delete of
// events bumps the tokens of the days it changed, after the delete: the job recomputes them and reports read them
// live meanwhile.

// eventDays returns the UTC days with events of the given visits (read before they are deleted).
func (db *DB) eventDays(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64) ([]time.Time, error) {
	rows, err := db.Conn.Query(ctx, "SELECT DISTINCT toDate(ts) FROM events WHERE org_id = ? AND site_id = ? AND has(?, session_id)",
		orgID, siteID, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("days of visits: %w", err)
	}
	defer rows.Close()
	var days []time.Time
	for rows.Next() {
		var d time.Time
		if err := rows.Scan(&d); err != nil {
			return nil, fmt.Errorf("days of visits: %w", err)
		}
		days = append(days, d)
	}
	return days, rows.Err()
}

// touchDays bumps the change tokens of a site's days.
func (db *DB) touchDays(ctx context.Context, orgID, siteID uint32, days []time.Time) error {
	if len(days) == 0 {
		return nil
	}
	if err := db.Conn.Exec(ctx, "INSERT INTO event_days (org_id, site_id, day, n) SELECT ?, ?, toDate(arrayJoin(?)), 1",
		orgID, siteID, days); err != nil {
		return fmt.Errorf("touch rollup days: %w", err)
	}
	return nil
}

// forgetRollupDays deletes a site's rollup states and rows (every generation and zone) of the local days around the
// UTC days (a local day starts up to 14 hours before or after its UTC day): without a state queries read those days
// live and the job computes them again. GDPR erasure: rows that hold an erased visitor's hashes go now, not at the
// next recompute (whose DELETE of older generations is never applied to disk).
func (db *DB) forgetRollupDays(ctx context.Context, orgID, siteID uint32, days []time.Time) error {
	var around []time.Time
	for _, d := range days {
		around = append(around, d.AddDate(0, 0, -1), d, d.AddDate(0, 0, 1))
	}
	for _, t := range []string{"rollup_state", "rollup_days"} { // the state first: no query serves a day without rows
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ? AND has(arrayMap(x -> toDate(x), ?), day)",
			orgID, siteID, around); err != nil {
			return fmt.Errorf("delete rollup days of visits from %s: %w", t, err)
		}
	}
	return nil
}

// dropRollupDays deletes a site's tokens and rollup rows of the days before before (nil: all days), after their
// events were deleted, and bumps the token of the day before falls in (its remaining events are recomputed).
func (db *DB) dropRollupDays(ctx context.Context, orgID, siteID uint32, before *time.Time) error {
	cond, args := "", []any{orgID, siteID}
	if before != nil {
		cond, args = " AND day < toDate(?)", append(args, *before)
	}
	for _, t := range []string{"event_days", "rollup_days", "rollup_state"} {
		if err := db.Conn.Exec(ctx, "DELETE FROM "+t+" WHERE org_id = ? AND site_id = ?"+cond, args...); err != nil {
			return fmt.Errorf("delete rollup days from %s: %w", t, err)
		}
	}
	if before == nil {
		return nil
	}
	return db.touchDays(ctx, orgID, siteID, []time.Time{*before})
}
