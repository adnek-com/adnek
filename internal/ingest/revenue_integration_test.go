//go:build integration

package ingest_test

import (
	"io"
	"log/slog"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/fx"
	"github.com/adnek-com/adnek/internal/ingest"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationMixedCurrencyAndRefunds runs orders in two currencies and refunds through the ingest worker into
// ClickHouse (embedded ECB rates) and reads them back through the semantic layer: converted and original amounts are
// stored, refunds lower revenue on their order's day and visit without adding a visit, and re-sent or orphaned refunds
// are dropped.
func TestIntegrationMixedCurrencyAndRefunds(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := clickhouse.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	enr, err := enrich.New("")
	if err != nil {
		t.Fatal(err)
	}
	w := ingest.NewWorker(db, session.NewMemory(30*time.Minute, 0), enr, slog.New(slog.NewTextHandler(io.Discard, nil))).
		DedupOrders(db).ConvertCurrencies(fx.NewRates()).BookRefunds(db)
	handle := func(batch ...event.Raw) {
		t.Helper()
		commit, err := w.Handle(ctx, batch)
		if err != nil {
			t.Fatal(err)
		}
		if err := commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Friday 2026-12-11: 1 EUR = 1.0820 USD (embedded file); Saturday uses Friday's rate.
	fri := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	sat := fri.AddDate(0, 0, 1)
	ev := func(vid uint64, at time.Time, typ string, ec *event.Ecommerce) event.Raw {
		return event.Raw{EventID: uuid.New(), OrgID: 1, SiteID: 1, Timestamp: at, Type: typ, URL: "https://shop.example/",
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36",
			VisitorID: vid, Ecommerce: ec}
	}
	handle(
		ev(1, fri, event.TypePageview, nil),
		ev(1, fri.Add(time.Minute), event.TypeOrder, &event.Ecommerce{OrderID: "EU-1", Revenue: 100, Currency: "EUR"}),
		ev(2, fri, event.TypePageview, nil),
		ev(2, fri.Add(time.Minute), event.TypeOrder, &event.Ecommerce{OrderID: "US-1", Revenue: 108.2, Tax: 10.82, Currency: "EUR",
			OriginalCurrency: "USD", Items: []event.Item{{SKU: "A", Price: 54.1, Quantity: 2}}}),
		ev(3, sat, event.TypePageview, nil),
		ev(3, sat.Add(time.Minute), event.TypeOrder, &event.Ecommerce{OrderID: "US-2", Revenue: 21.64, Currency: "EUR", OriginalCurrency: "USD"}),
	)
	refund := func(order, rid string, amount float64, cur string) event.Raw {
		r := ev(99, sat.AddDate(0, 0, 5), event.TypeRefund, &event.Ecommerce{OrderID: order, Revenue: amount, Currency: "EUR", OriginalCurrency: cur})
		if rid != "" {
			r.Props = map[string]string{event.PropRefundID: rid}
		}
		return r
	}
	handle(
		refund("EU-1", "R-1", 30, ""),
		refund("EU-1", "R-1", 30, ""), // the same refund in the batch
		refund("US-1", "", 0, ""),     // the whole order
		refund("NOPE", "", 5, ""),     // no such order
		refund("US-2", "half", 10.82, "USD"),
	)
	handle(refund("EU-1", "R-1", 30, "")) // re-sent later: already booked

	var cur string
	var rev, fxRate float64
	if err := db.Conn.QueryRow(ctx, "SELECT original_currency, toFloat64(original_revenue), fx_rate, toFloat64(revenue) FROM events "+
		"WHERE order_id = 'US-1' AND type = 'order'").Scan(&cur, &rev, &fxRate, new(float64)); err != nil {
		t.Fatal(err)
	}
	if cur != "USD" || rev != 108.2 || math.Abs(fxRate-1/1.082) > 1e-12 {
		t.Errorf("stored original: %s %v rate %v", cur, rev, fxRate)
	}

	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	period := semantic.Query{SiteIDs: []uint32{1}, From: "2026-12-11", To: "2026-12-12", Timezone: "UTC"}
	run := func(e *semantic.Engine, metrics ...string) []any {
		t.Helper()
		q := period
		q.Metrics = metrics
		res, err := e.Run(ctx, scope, q)
		if err != nil {
			t.Fatalf("%v: %v", metrics, err)
		}
		return res.Rows[0]
	}
	fast := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	raw := semantic.NewEngine(db.Conn, semantic.DefaultCatalog().RawOnly(), time.Minute)
	// 100 + 100 (108.20 USD) + 20 (21.64 USD) − 30 − 100 − 10 (10.82 USD at the order's rate) = 80.
	if got := run(fast, "revenue", "orders", "refunds", "refunded_revenue"); !reflect.DeepEqual(got, []any{80.0, uint64(3), uint64(3), 140.0}) {
		t.Errorf("event mode: %v", got)
	}
	// Session mode (visits table and raw): refunds add no visit and no action; revenue per visit is net.
	for name, e := range map[string]*semantic.Engine{"visits table": fast, "raw": raw} {
		if got := run(e, "visits", "visitors", "revenue", "bounce_rate", "revenue_per_visit"); !reflect.DeepEqual(got, []any{uint64(3), uint64(3), 80.0, 0.0, 26.67}) {
			t.Errorf("%s: session mode %v", name, got)
		}
	}
	orders, err := fast.Orders(ctx, 1, 1, semantic.OrdersQuery{From: "2026-12-11", To: "2026-12-12", Timezone: "UTC", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]semantic.Order{}
	for _, o := range orders {
		byID[o.OrderID] = o
	}
	if len(orders) != 3 || byID["EU-1"].Refunded != 30 || byID["EU-1"].Revenue != 100 || byID["US-1"].Refunded != 100 ||
		byID["US-1"].OriginalCurrency != "USD" || byID["US-1"].OriginalRevenue != 108.2 || byID["US-1"].Tax != 10 ||
		byID["US-1"].Items[0].Price != 50 || byID["US-2"].Revenue != 20 || byID["US-2"].Refunded != 10 {
		t.Errorf("orders log %+v", orders)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events WHERE type = 'refund'").Scan(&n); err != nil || n != 3 {
		t.Errorf("refund rows %d, %v; want 3", n, err)
	}
}
