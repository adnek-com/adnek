package clickhouse

import (
	"context"
	"fmt"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

// RefundTargets returns, for refunds of a site, the stored orders with the given ids (the first one per id, with every
// field a refund row copies: time, visit, visitor and the visit-level columns) and the refund ids already stored per
// order with the amount each refunded in the site currency (ingest/refunds.go). The bloom filter index on order_id
// (migration 00005) skips the granules without them.
// A new visit-level column of events must be read here too, or refund rows leave it empty.
func (db *DB) RefundTargets(ctx context.Context, orgID, siteID uint32, ids []string) (map[string]event.Event, map[string]map[string]float64, error) {
	orders, refunds := map[string]event.Event{}, map[string]map[string]float64{}
	if len(ids) == 0 {
		return orders, refunds, nil
	}
	args := []any{orgID, siteID}
	for _, id := range ids {
		args = append(args, id)
	}
	q := "SELECT order_id, type, props['refund_id'], ts, session_id, visitor_id, user_id, url, path, host, title," +
		" referrer, referrer_host, channel, utm_source, utm_medium, utm_campaign, utm_term, utm_content, entry_path," +
		" country, region, city, device_type, os, os_version, browser, browser_version, screen, language, ai_agent," +
		" consent, device_model, app_version, app_build, platform," +
		" toFloat64(revenue), currency, original_currency, toFloat64(original_revenue), fx_rate" +
		" FROM events WHERE org_id = ? AND site_id = ? AND type IN ('order', 'refund') AND order_id IN (" +
		strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ") + ") ORDER BY ts, event_id"
	rows, err := db.Conn.Query(ctx, q, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("refund targets: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, typ, refundID string
			consent           uint8
			e                 = event.Event{OrgID: orgID, SiteID: siteID, Ecommerce: &event.Ecommerce{}}
			ec                = e.Ecommerce
		)
		if err := rows.Scan(&id, &typ, &refundID, &e.Timestamp, &e.SessionID, &e.VisitorID, &e.UserID, &e.URL, &e.Path, &e.Host, &e.Title,
			&e.Referrer, &e.ReferrerHost, &e.Channel, &e.UTMSource, &e.UTMMedium, &e.UTMCampaign, &e.UTMTerm, &e.UTMContent, &e.EntryPath,
			&e.Country, &e.Region, &e.City, &e.DeviceType, &e.OS, &e.OSVersion, &e.Browser, &e.BrowserVersion, &e.Screen, &e.Language, &e.AIAgent,
			&consent, &e.DeviceModel, &e.AppVersion, &e.AppBuild, &e.Platform,
			&ec.Revenue, &ec.Currency, &ec.OriginalCurrency, &ec.OriginalRevenue, &ec.FXRate); err != nil {
			return nil, nil, fmt.Errorf("refund targets: scan: %w", err)
		}
		if typ == event.TypeRefund {
			if refunds[id] == nil {
				refunds[id] = map[string]float64{}
			}
			refunds[id][refundID] = -ec.Revenue // stored negative
			continue
		}
		if _, seen := orders[id]; !seen {
			e.Type, e.Consent, ec.OrderID = typ, consent == 1, id
			orders[id] = e
		}
	}
	return orders, refunds, rows.Err()
}
