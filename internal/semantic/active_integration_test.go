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

// TestIntegrationActiveUsers checks DAU, WAU, MAU and stickiness on a real ClickHouse: trailing windows reach before
// the period, days without events stay in the windows and the averages, a filter narrows the actions.
func TestIntegrationActiveUsers(t *testing.T) {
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

	at := func(day string, visitor uint64, platform string) event.Event {
		ts, _ := time.Parse(time.DateOnly, day)
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: ts.Add(10 * time.Hour), EventID: uuid.New(), SessionID: visitor*1000 + uint64(ts.Day()),
			VisitorID: visitor, Type: event.TypePageview, Path: "/", URL: "app://com.example.shop/", EntryPath: "/", Platform: platform}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		at("2026-03-20", 9, "ios"), // before the period: only in the windows
		at("2026-04-01", 1, "ios"), at("2026-04-01", 2, "android"),
		at("2026-04-03", 1, "ios"),
		at("2026-04-05", 3, "android"),
		{OrgID: 1, SiteID: 1, Timestamp: time.Date(2026, 4, 5, 11, 0, 0, 0, time.UTC), EventID: uuid.New(), VisitorID: 4,
			Type: event.TypeException, Name: "E", Path: "/"}, // joined no visit: not active
	}); err != nil {
		t.Fatal(err)
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(q semantic.Query) *semantic.Result {
		t.Helper()
		q.SiteIDs, q.From, q.To = []uint32{1}, "2026-04-01", "2026-04-07"
		res, err := eng.Run(ctx, scope, q)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	daily := run(semantic.Query{Metrics: []string{"dau", "wau", "mau", "stickiness"}, Interval: "day", Totals: true})
	want := [][]any{
		{"2026-04-01", 2.0, 2.0, 3.0, 66.7},
		{"2026-04-02", 0.0, 2.0, 3.0, 0.0},
		{"2026-04-03", 1.0, 2.0, 3.0, 33.3},
		{"2026-04-04", 0.0, 2.0, 3.0, 0.0},
		{"2026-04-05", 1.0, 3.0, 4.0, 25.0},
		{"2026-04-06", 0.0, 3.0, 4.0, 0.0},
		{"2026-04-07", 0.0, 3.0, 4.0, 0.0},
	}
	if !reflect.DeepEqual(daily.Rows, want) {
		t.Errorf("daily = %v, want %v", daily.Rows, want)
	}
	// Totals: the averages over the 7 days; stickiness = sum(DAU) / sum(MAU) = 4 / 24.
	if wt := map[string]any{"dau": 0.6, "wau": 2.4, "mau": 3.4, "stickiness": 16.7}; !reflect.DeepEqual(daily.Totals, wt) {
		t.Errorf("totals = %v, want %v", daily.Totals, wt)
	}
	if got := run(semantic.Query{Metrics: []string{"mau"}}).Rows; !reflect.DeepEqual(got, [][]any{{3.4}}) {
		t.Errorf("period = %v, want [[3.4]]", got)
	}
	ios := run(semantic.Query{Metrics: []string{"dau", "mau"}, Filters: []semantic.Filter{{Dimension: "platform", Op: "eq", Values: []string{"ios"}}}, Interval: "week"})
	// Week of Mar 30 (Apr 1-5 in the period): DAU 1, 0, 1, 0, 0; MAU 2 (visitors 9 and 1). Week of Apr 6: DAU 0, MAU 2.
	if want := [][]any{{"2026-03-30", 0.4, 2.0}, {"2026-04-06", 0.0, 2.0}}; !reflect.DeepEqual(ios.Rows, want) {
		t.Errorf("ios weekly = %v, want %v", ios.Rows, want)
	}
}
