package clickhouse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
)

// WriteHeatmaps inserts the rows of heatmap events (event.HeatmapRows) into heatmaps as one batch, with a
// deduplication token from the event ids, so a retried write of the same events is dropped by ClickHouse.
// ponytail: a queue redelivery regroups events into another batch and counts them twice (the table sums); heatmaps
// are sampled estimates, so that rare double count is accepted instead of a lookup per event.
func (db *DB) WriteHeatmaps(ctx context.Context, events []event.Raw) error {
	var rows []event.HeatmapRow
	ids := make([]uuid.UUID, 0, len(events))
	for _, e := range events {
		rows = append(rows, event.HeatmapRows(e)...)
		ids = append(ids, e.EventID)
	}
	if len(rows) == 0 {
		return nil
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	h := sha256.New()
	for _, id := range ids {
		h.Write(id[:])
	}
	ctx = ch.Context(ctx, ch.WithSettings(ch.Settings{"insert_deduplication_token": "hm-" + hex.EncodeToString(h.Sum(nil))}))
	batch, err := db.Conn.PrepareBatch(ctx, "INSERT INTO heatmaps (org_id, site_id, hour, url, device, kind, selector, x, y, px, py, reach_from, reach_to, n)")
	if err != nil {
		return fmt.Errorf("write heatmaps: prepare: %w", err)
	}
	defer batch.Close()
	for _, r := range rows {
		if err := batch.Append(r.OrgID, r.SiteID, r.Hour, r.URL, r.Device, r.Kind, r.Selector, r.X, r.Y, r.PX, r.PY,
			r.ReachFrom, r.ReachTo, r.N); err != nil {
			return fmt.Errorf("write heatmaps: append: %w", err)
		}
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write heatmaps: send: %w", err)
	}
	return nil
}
