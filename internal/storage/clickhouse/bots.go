package clickhouse

import (
	"context"
	"fmt"

	"github.com/adnek-com/adnek/internal/event"
)

// WriteBotHits inserts bot hits (ClickHouse 00023) as one batch. Rows written twice (a redelivered batch, a log
// imported again) share their hit id and collapse on merge; reports read bot_hits with FINAL.
func (db *DB) WriteBotHits(ctx context.Context, rows []event.BotRow) error {
	if len(rows) == 0 {
		return nil
	}
	batch, err := db.Conn.PrepareBatch(ctx, "INSERT INTO bot_hits (org_id, site_id, ts, hit_id, bot, category, host, path, status, source)")
	if err != nil {
		return fmt.Errorf("write bot hits: prepare: %w", err)
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(r.OrgID, r.SiteID, r.Timestamp, r.HitID, r.Bot, r.Category, r.Host, r.Path, r.Status, r.Source); err != nil {
			return fmt.Errorf("write bot hits: append: %w", err)
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write bot hits: send: %w", err)
	}
	return nil
}
