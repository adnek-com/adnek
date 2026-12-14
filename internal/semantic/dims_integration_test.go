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

// TestIntegrationDerivedDimensions checks the query-time dimensions search_engine, social_network (registrable
// domain of the referrer per channel) and page_status (status prop of pageviews) on a real ClickHouse.
func TestIntegrationDerivedDimensions(t *testing.T) {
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

	day := time.Date(2026, 2, 3, 10, 0, 0, 0, time.UTC)
	visit := func(session uint64, channel, ref string, props map[string]string, path string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(session) * time.Minute), EventID: uuid.New(),
			SessionID: session, VisitorID: session, Type: event.TypePageview, Path: path, URL: "https://shop.de" + path,
			EntryPath: path, Channel: channel, ReferrerHost: ref, Props: props}
	}
	notFound := map[string]string{event.PropStatus: "404"}
	// A custom event on a page and title no pageview has: no row of its own in page breakdowns.
	custom := visit(7, "direct", "", nil, "/event-only")
	custom.Type, custom.Name, custom.Title = event.TypeEvent, "signup", "Signup modal"
	if err := db.WriteEvents(ctx, []event.Event{
		custom,
		visit(1, "search", "google.co.uk", nil, "/"),
		visit(2, "search", "google.co.uk", nil, "/"),
		visit(3, "search", "search.brave.com", nil, "/"),
		visit(4, "social", "l.facebook.com", nil, "/"),
		visit(5, "social", "m.facebook.com", notFound, "/old"),
		visit(6, "direct", "", notFound, "/old"),
	}); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(metric, dim string, filters ...semantic.Filter) [][]any {
		t.Helper()
		res, err := eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: "2026-02-03", To: "2026-02-03",
			Metrics: []string{metric}, Dimensions: []string{dim}, Filters: filters,
			Sort: []semantic.Sort{{Field: metric, Desc: true}, {Field: dim}}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Rows
	}
	search := semantic.Filter{Dimension: "channel", Op: "eq", Values: []string{"search"}}
	for _, tc := range []struct {
		name string
		got  [][]any
		want [][]any
	}{
		{"search engines", run("visits", "search_engine", search), [][]any{{"google.co.uk", uint64(2)}, {"brave.com", uint64(1)}}},
		{"search engines, session mode", run("bounce_rate", "search_engine", search), [][]any{{"brave.com", 100.0}, {"google.co.uk", 100.0}}},
		{"social networks", run("visits", "social_network", semantic.Filter{Dimension: "channel", Op: "eq", Values: []string{"social"}}),
			[][]any{{"facebook.com", uint64(2)}}},
		{"not found pages", run("pageviews", "page", semantic.Filter{Dimension: "page_status", Op: "eq", Values: []string{"404"}}),
			[][]any{{"/old", uint64(2)}}},
		{"pages viewed only", run("pageviews", "page"), [][]any{{"/", uint64(4)}, {"/old", uint64(2)}}},
		{"titles viewed only", run("visitors", "title"), [][]any{{"", uint64(6)}}},
	} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}
