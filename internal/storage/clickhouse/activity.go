package clickhouse

import (
	"context"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/adnek-com/adnek/internal/sites"
)

// activityTimeout bounds the activity scan; callers degrade to unknown times on error.
const activityTimeout = 2 * time.Second

// Activity returns the first and latest event time per site of org orgID. Sites without events are absent.
// No FINAL: duplicate rows do not change min/max.
// ponytail: full scan of the org's ts column per cache miss, cut off after activityTimeout; add an
// AggregatingMergeTree MV site_activity (org_id, site_id, minState(ts), maxState(ts)) when orgs reach ~100M events.
func (db *DB) Activity(ctx context.Context, orgID uint32) (map[uint32]sites.Activity, error) {
	ctx, cancel := context.WithTimeout(ctx, activityTimeout)
	defer cancel()
	ctx = ch.Context(ctx, ch.WithSettings(db.withTenant(ch.Settings{"max_execution_time": int(activityTimeout.Seconds())}, orgID, nil)))
	rows, err := db.Conn.Query(ctx, "SELECT site_id, min(ts), max(ts) FROM events WHERE org_id = ? GROUP BY site_id", orgID)
	if err != nil {
		return nil, fmt.Errorf("site activity: %w", err)
	}
	defer rows.Close()
	out := map[uint32]sites.Activity{}
	for rows.Next() {
		var id uint32
		var first, last time.Time
		if err := rows.Scan(&id, &first, &last); err != nil {
			return nil, fmt.Errorf("site activity: scan: %w", err)
		}
		out[id] = sites.Activity{FirstEventAt: first.UTC(), LastEventAt: last.UTC()}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("site activity: %w", err)
	}
	return out, nil
}
