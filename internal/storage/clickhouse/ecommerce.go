package clickhouse

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

var insertItemsSQL = "INSERT INTO ecommerce_items (org_id, site_id, ts, event_id, session_id, kind, order_id, sku, name, category, price, quantity, currency)"

// decimal formats an amount for a Decimal(18, 4) column (the driver takes decimals as strings).
func decimal(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }

// writeItems inserts the items of the ecommerce events in events into ecommerce_items (migration 00005). ctx
// carries the events' deduplication token: a retried batch drops the items as well (per-table dedup window).
func (db *DB) writeItems(ctx context.Context, events []event.Event) error {
	var batch interface {
		Append(v ...any) error
		Send() error
		Close() error
	}
	for i := range events {
		e := &events[i]
		if e.Ecommerce == nil || len(e.Ecommerce.Items) == 0 {
			continue
		}
		if batch == nil {
			b, err := db.Conn.PrepareBatch(ctx, insertItemsSQL)
			if err != nil {
				return fmt.Errorf("write items: prepare: %w", err)
			}
			defer b.Close()
			batch = b
		}
		ec, kind := e.Ecommerce, event.ItemKind(e.Type)
		for _, it := range ec.Items {
			if err := batch.Append(e.OrgID, e.SiteID, e.Timestamp, e.EventID, e.SessionID, kind, ec.OrderID,
				it.SKU, it.Name, it.Category, decimal(it.Price), it.Quantity, ec.Currency); err != nil {
				return fmt.Errorf("write items: append: %w", err)
			}
		}
	}
	if batch == nil {
		return nil
	}
	if err := batch.Send(); err != nil {
		return fmt.Errorf("write items: send: %w", err)
	}
	return nil
}

// KnownOrders returns, for each of ids already stored as an order of the site, the visitors that sent it: ingest
// drops an order its visitor re-sends (a reloaded thank-you page), not one another visitor claims with the same id.
// The bloom filter index on order_id (migration 00005) skips the granules without them.
func (db *DB) KnownOrders(ctx context.Context, orgID, siteID uint32, ids []string) (map[string][]uint64, error) {
	known := map[string][]uint64{}
	if len(ids) == 0 {
		return known, nil
	}
	args := []any{orgID, siteID}
	for _, id := range ids {
		args = append(args, id)
	}
	q := "SELECT DISTINCT order_id, visitor_id FROM events WHERE org_id = ? AND site_id = ? AND type = 'order' AND order_id IN (" +
		strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ") + ")"
	rows, err := db.Conn.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("known orders: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var vid uint64
		if err := rows.Scan(&id, &vid); err != nil {
			return nil, fmt.Errorf("known orders: scan: %w", err)
		}
		known[id] = append(known[id], vid)
	}
	return known, rows.Err()
}
