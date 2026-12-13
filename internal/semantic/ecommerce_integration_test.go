//go:build integration

package semantic_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationEcommerce writes ecommerce events like the worker (events + ecommerce_items + sessions_mv) and
// checks every ecommerce metric in event, session (raw and sessions table) and items mode, the orders log, the
// order lookup of the worker, and that retention and site deletion remove the items.
func TestIntegrationEcommerce(t *testing.T) {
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

	t0 := time.Date(2026, 3, 10, 10, 0, 0, 0, time.UTC)
	var evs []event.Event
	add := func(session uint64, at time.Duration, typ string, ec *event.Ecommerce) {
		evs = append(evs, event.Event{OrgID: 1, SiteID: 1, Timestamp: t0.Add(at), EventID: uuid.New(), SessionID: session,
			VisitorID: session, Type: typ, Path: "/", Channel: []string{"search", "direct"}[session%2], Ecommerce: ec})
	}
	mug := event.Item{SKU: "MUG", Name: "Mug", Category: "Kitchen", Price: 12.5}
	tea := event.Item{SKU: "TEA", Name: "Tea", Category: "Food", Price: 4}
	qty := func(it event.Item, q uint32) event.Item { it.Quantity = q; return it }
	// Visit 1 (direct): product page (pageview + product view), cart, order of 2 mugs + 1 tea.
	add(1, 0, event.TypePageview, nil)
	add(1, time.Second, event.TypeProductView, &event.Ecommerce{Currency: "EUR", Items: []event.Item{mug}})
	add(1, time.Minute, event.TypeCartUpdate, &event.Ecommerce{Revenue: 29, Currency: "EUR", Items: []event.Item{qty(mug, 2), qty(tea, 1)}})
	add(1, 2*time.Minute, event.TypeOrder, &event.Ecommerce{OrderID: "A-1", Revenue: 33.9, Subtotal: 29, Tax: 4.9, Currency: "EUR",
		Items: []event.Item{qty(mug, 2), qty(tea, 1)}})
	// Visit 2 (search): product view only: a bounce (the product view is no action).
	add(2, 0, event.TypePageview, &event.Ecommerce{Currency: "EUR", Items: []event.Item{tea}}) // Matomo-style product pageview
	// Visit 3 (direct): cart, no order: abandoned.
	add(3, 0, event.TypePageview, nil)
	add(3, time.Minute, event.TypeCartUpdate, &event.Ecommerce{Revenue: 4, Currency: "EUR", Items: []event.Item{qty(tea, 1)}})
	// Visit 4 (search): an order without items.
	add(4, 0, event.TypePageview, nil)
	add(4, time.Minute, event.TypeOrder, &event.Ecommerce{OrderID: "B-2", Revenue: 100, Shipping: 5, Currency: "EUR"})
	if err := db.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteEvents(ctx, evs); err != nil { // a retried batch: dropped in events, sessions and items
		t.Fatal(err)
	}

	known, err := db.KnownOrders(ctx, 1, 1, []string{"A-1", "nope", "B-2"})
	if err != nil || !reflect.DeepEqual(known, map[string][]uint64{"A-1": {1}, "B-2": {4}}) {
		t.Fatalf("known orders %v, %v", known, err)
	}
	if other, _ := db.KnownOrders(ctx, 1, 2, []string{"A-1"}); len(other) != 0 {
		t.Errorf("order ids are per site, got %v on site 2", other)
	}

	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	period := semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-10", To: "2026-03-10"}
	run := func(e *semantic.Engine, q semantic.Query) *semantic.Result {
		t.Helper()
		res, err := e.Run(ctx, scope, q)
		if err != nil {
			t.Fatalf("%v: %v", q.Metrics, err)
		}
		return res
	}
	fast := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	raw := semantic.NewEngine(db.Conn, semantic.DefaultCatalog().RawOnly(), time.Minute)

	q := period
	q.Metrics = []string{"revenue", "orders", "average_order_value"}
	if got := run(fast, q).Rows[0]; !reflect.DeepEqual(got, []any{133.9, uint64(2), 66.95}) {
		t.Errorf("event mode totals %v", got)
	}

	q.Metrics = []string{"visits", "ecommerce_conversion_rate", "abandoned_carts", "revenue_per_visit", "cart_visits", "order_visits",
		"bounce_rate", "orders", "revenue"}
	want := []any{uint64(4), 50.0, uint64(1), 33.48, uint64(2), uint64(2), 25.0, uint64(2), 133.9}
	for name, e := range map[string]*semantic.Engine{"sessions table": fast, "raw": raw} {
		if got := run(e, q).Rows[0]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: session mode %v, want %v", name, got, want)
		}
	}
	q.Dimensions = []string{"channel"}
	q.Sort = []semantic.Sort{{Field: "channel"}}
	q.Metrics = []string{"revenue", "abandoned_carts"}
	if got := run(fast, q).Rows; !reflect.DeepEqual(got, [][]any{{"direct", 33.9, uint64(1)}, {"search", 100.0, uint64(0)}}) {
		t.Errorf("by channel %v", got)
	}

	q = period
	q.Metrics = []string{"revenue", "products_sold", "orders", "product_views"}
	q.Dimensions = []string{"product_sku"}
	q.Sort = []semantic.Sort{{Field: "product_sku"}}
	q.Totals = true
	res := run(fast, q)
	if !reflect.DeepEqual(res.Rows, [][]any{{"MUG", 25.0, uint64(2), uint64(1), uint64(1)}, {"TEA", 4.0, uint64(1), uint64(1), uint64(1)}}) {
		t.Errorf("products %v", res.Rows)
	}
	if res.Totals["revenue"] != 29.0 || res.Totals["product_views"] != uint64(2) {
		t.Errorf("product totals %v", res.Totals)
	}
	q.Dimensions, q.Totals = []string{"product_category"}, false
	q.Sort = nil
	q.Filters = []semantic.Filter{{Dimension: "product_name", Op: "eq", Values: []string{"Mug"}}}
	if got := run(fast, q).Rows; !reflect.DeepEqual(got, [][]any{{"Kitchen", 25.0, uint64(2), uint64(1), uint64(1)}}) {
		t.Errorf("category filtered %v", got)
	}

	oq := semantic.OrdersQuery{From: "2026-03-10", To: "2026-03-10", Limit: 10}
	orders, err := fast.Orders(ctx, 1, 1, oq)
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 2 || orders[1].OrderID != "B-2" || orders[1].Revenue != 100 || orders[1].Shipping != 5 || len(orders[1].Items) != 0 ||
		orders[0].OrderID != "A-1" || orders[0].Tax != 4.9 || orders[0].Currency != "EUR" ||
		!reflect.DeepEqual(orders[0].Items, []semantic.OrderItem{{SKU: "MUG", Name: "Mug", Category: "Kitchen", Price: 12.5, Quantity: 2},
			{SKU: "TEA", Name: "Tea", Category: "Food", Price: 4, Quantity: 1}}) {
		t.Errorf("orders %+v", orders)
	}
	if other, err := fast.Orders(ctx, 2, 1, oq); err != nil || len(other) != 0 {
		t.Errorf("another org sees %v, %v", other, err)
	}

	count := func() (n uint64) {
		if err := db.Conn.QueryRow(ctx, "SELECT count() FROM ecommerce_items WHERE site_id = 1").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 7 {
		t.Fatalf("items %d, want 7 (2 views, 3 cart lines, 2 order lines; the retry dropped)", n)
	}
	if _, err := db.DeleteEventsBefore(ctx, 1, 1, t0.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 5 {
		t.Errorf("retention left %d items, want 5 (both product views are older)", n)
	}
	if err := db.DeleteSiteEvents(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Errorf("site deletion left %d items", n)
	}
}
