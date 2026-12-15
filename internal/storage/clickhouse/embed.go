package clickhouse

import (
	"context"
	"fmt"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
)

// propBeforeTimeout bounds HasPropBefore; the caller treats an error as "unknown" and warns nobody.
const propBeforeTimeout = 5 * time.Second

// HasPropBefore reports whether an event of one of org's sites before the time before carries the custom property
// key. Embed profiles use it to warn that a srv_ property has data from before the collector trusted it.
// ponytail: scans props of the sites' events before `before` (stops at the first hit), cut off after
// propBeforeTimeout; it runs only when an owner saves an embed profile.
func (db *DB) HasPropBefore(ctx context.Context, orgID uint32, siteIDs []uint32, key string, before time.Time) (bool, error) {
	if len(siteIDs) == 0 {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, propBeforeTimeout)
	defer cancel()
	ctx = ch.Context(ctx, ch.WithSettings(db.withTenant(ch.Settings{"max_execution_time": int(propBeforeTimeout.Seconds())}, orgID, siteIDs)))
	args := []any{orgID}
	for _, id := range siteIDs {
		args = append(args, id)
	}
	args = append(args, before, key)
	rows, err := db.Conn.Query(ctx, "SELECT 1 FROM events WHERE org_id = ? AND site_id IN (?"+strings.Repeat(", ?", len(siteIDs)-1)+
		") AND ts < ? AND mapContains(props, ?) LIMIT 1", args...)
	if err != nil {
		return false, fmt.Errorf("prop before: %w", err)
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}
