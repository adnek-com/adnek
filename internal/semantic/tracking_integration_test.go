//go:build integration

package semantic_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationTracking checks the tracking extensions on a real ClickHouse: passive
// events never end a bounce (raw path and sessions table alike), visit-scoped custom dimensions, site search,
// time on page and Web Vitals.
func TestIntegrationTracking(t *testing.T) {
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
	ev := func(session uint64, sec int, typ, path string, props map[string]string, dur uint32) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(session)*time.Hour + time.Duration(sec)*time.Second),
			EventID: uuid.New(), SessionID: session, VisitorID: session, Type: typ, Path: path, URL: "https://shop.de" + path,
			EntryPath: "/", Props: props, DurationMS: dur}
	}
	named := func(e event.Event, pageID string) event.Event { e.Name = pageID; return e }
	if err := db.WriteEvents(ctx, []event.Event{
		// Visit 1: one pageview + a heartbeat + engagement + an impression: still a bounce; 40 s on the page (the
		// reports share a page id: the largest counts, not the sum).
		ev(1, 0, event.TypePageview, "/", nil, 0),
		named(ev(1, 15, event.TypeEngagement, "/", map[string]string{"scroll": "30"}, 15_000), "p1"),
		named(ev(1, 40, event.TypeEngagement, "/", map[string]string{"lcp": "2000", "cls": "0.3", "scroll": "80"}, 40_000), "p1"), // scroll depth: the deepest report counts
		ev(1, 5, event.TypeContentImpression, "/", map[string]string{"content_name": "Hero"}, 0),
		// Visit 2: plan set after login, a search without results.
		ev(2, 0, event.TypePageview, "/", nil, 0),
		ev(2, 10, event.TypeEvent, "/", map[string]string{"plan": "pro"}, 0),
		ev(2, 20, event.TypeSearch, "/", map[string]string{"search": "mug", "search_count": "0"}, 0),
		ev(2, 30, event.TypePageview, "/find", map[string]string{"search": "mug"}, 0),
		ev(2, 40, event.TypeEngagement, "/", map[string]string{"lcp": "5000", "scroll": "100"}, 20_000), // tracker before the heartbeat
	}); err != nil {
		t.Fatal(err)
	}

	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(cat *semantic.Catalog, metrics []string, dims ...string) [][]any {
		t.Helper()
		res, err := semantic.NewEngine(db.Conn, cat, 10*time.Second).Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1},
			From: "2026-02-03", To: "2026-02-03", Metrics: metrics, Dimensions: dims})
		if err != nil {
			t.Fatal(err)
		}
		return res.Rows
	}
	byDim := func(rows [][]any) [][]any {
		slices.SortFunc(rows, func(a, b []any) int { return strings.Compare(a[0].(string), b[0].(string)) })
		return rows
	}
	cat := semantic.DefaultCatalog()
	for _, tc := range []struct {
		name string
		got  [][]any
		want [][]any
	}{
		{"bounce rate, sessions table", run(cat, []string{"bounce_rate"}), [][]any{{50.0}}},
		{"bounce rate, raw events", run(cat.RawOnly(), []string{"bounce_rate"}), [][]any{{50.0}}},
		{"visit-scoped plan", run(cat, []string{"visits"}, "visit_props.plan"), [][]any{{"", uint64(1)}, {"pro", uint64(1)}}},
		// The keyword searched twice in visit 2 (adnek('search') and the URL) counts once.
		{"searches", run(cat, []string{"searches", "no_result_searches"}), [][]any{{uint64(1), uint64(1)}}},
		{"time on page", run(cat, []string{"avg_time_on_page"}, "page"), [][]any{{"/", 30.0}, {"/find", nil}}}, // not measured, not 0
		{"vitals not measured", run(cat, []string{"inp_p75"}), [][]any{{nil}}},
		{"lcp p75", run(cat, []string{"lcp_p75", "vitals_samples"}), [][]any{{4250.0, uint64(2)}}},
		{"scroll depth per page", run(cat, []string{"avg_scroll_depth"}, "page"), [][]any{{"/", 90.0}, {"/find", nil}}},
		{"deepest scroll per visit", byDim(run(cat, []string{"visits"}, "scroll_depth")), [][]any{{"100%", uint64(1)}, {"75-99%", uint64(1)}}}, // ties: sorted here
	} {
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}
