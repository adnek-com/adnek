//go:build integration

package clickhouse

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

// Redeliveries, partial writes and the sessions repair (backend review B1, B5):
//   - KnownEvents finds the events an earlier delivery wrote (ingest drops them on redelivery).
//   - Line items are written before the events: a failing items INSERT leaves no events behind, so a redelivery
//     does not find the order "known" and drop its items for good.
//   - RepairSessions removes a redelivery's over-count from sessions, gives the view's rows for clean data, and
//     bumps the day's change token.
func TestIntegrationRedeliveryAndRepair(t *testing.T) {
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
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	day := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	ev := func(session uint64, at time.Duration, typ string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(at), EventID: uuid.New(), SessionID: session, VisitorID: session,
			Type: typ, URL: "https://a.example/", Path: "/", Host: "a.example", EntryPath: "/", Channel: "direct", Country: "DE"}
	}
	var evs []event.Event
	for s := uint64(1); s <= 20; s++ {
		evs = append(evs, ev(s, time.Duration(s)*time.Minute, event.TypePageview), ev(s, time.Duration(s)*time.Minute+time.Second, event.TypeEvent),
			ev(s, time.Duration(s)*time.Minute+2*time.Second, event.TypeEngagement))
	}
	for i := 0; i < len(evs); i += 7 { // blocks that split visits, like the worker
		if err := db.WriteEvents(ctx, evs[i:min(i+7, len(evs))]); err != nil {
			t.Fatal(err)
		}
	}
	visits := func() [][]any {
		rows, err := db.Conn.Query(ctx, "SELECT session_id, actions, pageviews, events, start, end, country FROM sessions FINAL ORDER BY session_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out [][]any
		for rows.Next() {
			var id, a, pv, e uint64
			var s, en time.Time
			var c string
			if err := rows.Scan(&id, &a, &pv, &e, &s, &en, &c); err != nil {
				t.Fatal(err)
			}
			out = append(out, []any{id, a, pv, e, s, en, c})
		}
		return out
	}
	clean := visits()

	known, err := db.KnownEvents(ctx, 1, 1, day, day.Add(time.Hour), []uuid.UUID{evs[0].EventID, evs[5].EventID, uuid.New()})
	if err != nil || len(known) != 2 || !known[evs[0].EventID] || !known[evs[5].EventID] {
		t.Errorf("known events = %v, %v; want the two stored ones", known, err)
	}

	// A redelivery after a successful INSERT, regrouped: events collapse on merge, sessions over-count.
	if err := db.WriteEvents(ctx, []event.Event{evs[0], ev(99, 0, event.TypePageview)}); err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(visits()[:20], clean) {
		t.Fatal("the redelivery should have over-counted visit 1 (test premise)")
	}
	var tok0, tok1 uint64
	_ = db.Conn.QueryRow(ctx, "SELECT sum(n) FROM event_days WHERE day = toDate(?)", day).Scan(&tok0)
	if n, err := db.RepairSessions(ctx, day, day, day.AddDate(0, 0, 2)); err != nil || n != 1 {
		t.Fatalf("repair: %d, %v", n, err)
	}
	_ = db.Conn.QueryRow(ctx, "SELECT sum(n) FROM event_days WHERE day = toDate(?)", day).Scan(&tok1)
	if got := visits(); !reflect.DeepEqual(got[:20], clean) || len(got) != 21 {
		t.Errorf("after repair:\n got %v\nwant %v (+ visit 99)", got, clean)
	}
	if tok1 <= tok0 {
		t.Errorf("repair must bump the day's token: %d → %d", tok0, tok1)
	}

	// Items first: with ecommerce_items unavailable, the batch fails before its order reaches events.
	order := ev(50, time.Hour, event.TypeOrder)
	order.Ecommerce = &event.Ecommerce{OrderID: "o-1", Revenue: 10, Items: []event.Item{{SKU: "s", Name: "n", Price: 10, Quantity: 1}}}
	if err := db.Conn.Exec(ctx, "RENAME TABLE ecommerce_items TO ecommerce_items_away"); err != nil {
		t.Fatal(err)
	}
	werr := db.WriteEvents(ctx, []event.Event{order})
	if err := db.Conn.Exec(ctx, "RENAME TABLE ecommerce_items_away TO ecommerce_items"); err != nil {
		t.Fatal(err)
	}
	if werr == nil {
		t.Fatal("write with the items table missing: want an error")
	}
	if orders, err := db.KnownOrders(ctx, 1, 1, []string{"o-1"}); err != nil || len(orders["o-1"]) > 0 {
		t.Errorf("order stored although its items failed: %v, %v", orders, err)
	}
	if err := db.WriteEvents(ctx, []event.Event{order, ev(51, time.Hour, event.TypePageview)}); err != nil { // the redelivery
		t.Fatal(err)
	}
	var items uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM ecommerce_items WHERE order_id = 'o-1'").Scan(&items); err != nil || items != 1 {
		t.Errorf("items of the redelivered order = %d, %v; want 1", items, err)
	}
}
