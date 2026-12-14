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

	"github.com/adnek-com/adnek/internal/benchdata"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationSessionsEquivalence runs the same session-mode queries through the raw path (visits rebuilt from
// events) and the visits table, on generated visits written like the worker writes them (small blocks that
// split visits, many visits across midnight and a month boundary, a retried block), and requires identical
// results: every metric is exact in both paths (uniq is deterministic, so merging partial states equals one pass).
func TestIntegrationSessionsEquivalence(t *testing.T) {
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

	dev, err := benchdata.Devices()
	if err != nil {
		t.Fatal(err)
	}
	sites := []benchdata.Site{{ID: 1, OrgID: 1, Domain: "shop.example"}, {ID: 2, OrgID: 1, Domain: "blog.example"}, {ID: 3, OrgID: 1, Domain: "docs.example"}}
	g := benchdata.New(7, sites, []float64{1, 1.0 / 4, 1.0 / 9})
	first := time.Date(2026, 1, 27, 0, 0, 0, 0, time.UTC) // 2026-01-27 .. 2026-02-04, across a month boundary
	var evs []event.Event
	for i := range 12000 {
		v := g.Visit()
		day := g.Intn(9)
		at := first.AddDate(0, 0, day).Add(time.Duration(g.Hour())*time.Hour + time.Duration(g.Intn(3600))*time.Second +
			time.Duration(g.Intn(1000))*time.Millisecond)
		switch i % 8 {
		case 0: // just before a UTC midnight: across it
			at = first.AddDate(0, 0, day+1).Add(-time.Duration(1+g.Intn(600)) * time.Second)
		case 1: // just before a Berlin/Kolkata midnight (tz range boundaries)
			at = first.AddDate(0, 0, day).Add([]time.Duration{23 * time.Hour, 18*time.Hour + 30*time.Minute}[g.Intn(2)] -
				time.Duration(1+g.Intn(600))*time.Second)
		}
		evs = g.Events(&v, at, benchdata.VisitorID(&v, day), dev, evs)
	}
	for i := range 60 { // exceptions without a visit (session_id 0): errors, never traffic in either mode
		evs = append(evs, event.Event{OrgID: 1, SiteID: 1, EventID: uuid.New(), SessionID: 0, VisitorID: uint64(1)<<62 + uint64(i),
			Timestamp: first.Add(time.Duration(i) * 3 * time.Hour), Type: event.TypeException, Name: "TypeError", Channel: "search", Country: "DE"})
	}
	slices.SortFunc(evs, func(a, b event.Event) int { return a.Timestamp.Compare(b.Timestamp) })
	for b := range slices.Chunk(evs, 400) { // like the worker: visits split across insert blocks
		if err := db.WriteEvents(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.WriteEvents(ctx, evs[:400]); err != nil { // a retried block: dropped in events and sessions
		t.Fatal(err)
	}

	raw := semantic.NewEngine(db.Conn, semantic.DefaultCatalog().RawOnly(), time.Minute)
	cat := semantic.DefaultCatalog()
	fast := semantic.NewEngine(db.Conn, cat, time.Minute)

	all := []string{"visits", "bounce_rate", "avg_visit_duration", "visitors", "pageviews", "events", "outlinks", "downloads", "views_per_visit"}
	q := func(from, to, tz string, mut func(*semantic.Query)) semantic.Query {
		q := semantic.Query{SiteIDs: []uint32{1}, From: from, To: to, Timezone: tz, Metrics: all, Limit: 10000, Totals: true}
		if mut != nil {
			mut(&q)
		}
		return q
	}
	type tc struct {
		name string
		q    semantic.Query
	}
	tests := []tc{
		{"all days", q("2026-01-27", "2026-02-04", "", nil)},
		{"one day", q("2026-01-30", "2026-01-30", "", nil)},
		{"month boundary", q("2026-01-31", "2026-02-01", "", nil)},
		{"after month boundary", q("2026-02-01", "2026-02-02", "", nil)},
		{"Berlin", q("2026-01-29", "2026-02-02", "Europe/Berlin", nil)},
		{"Kolkata (+05:30)", q("2026-01-29", "2026-02-02", "Asia/Kolkata", nil)},
		{"New York", q("2026-01-28", "2026-02-01", "America/New_York", nil)},
		{"all sites by site", q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.SiteIDs, q.Dimensions = []uint32{1, 2, 3}, []string{"site"}
		})},
		{"by day in Berlin", q("2026-01-28", "2026-02-03", "Europe/Berlin", func(q *semantic.Query) { q.Interval = "day" })},
		{"by hour", q("2026-01-31", "2026-02-01", "", func(q *semantic.Query) { q.Interval = "hour" })},
		{"by week and channel", q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.Interval, q.Dimensions = "week", []string{"channel"}
		})},
		{"by month and device", q("2026-01-27", "2026-02-04", "Asia/Kolkata", func(q *semantic.Query) {
			q.Interval, q.Dimensions = "month", []string{"device_type", "browser"}
		})},
		{"visit filters", q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.Dimensions = []string{"entry_page"}
			q.Filters = []semantic.Filter{
				{Dimension: "country", Op: "in", Values: []string{"DE", "US", "FR"}},
				{Dimension: "channel", Op: "neq", Values: []string{"direct"}},
				{Dimension: "entry_page", Op: "starts_with", Values: []string{"/"}},
				{Dimension: "referrer_host", Op: "not_contains", Values: []string{"bing"}},
				{Dimension: "browser", Op: "not_in", Values: []string{"Firefox"}},
			}
		})},
	}
	// Every visit-level dimension once (exit_page is computed per visit from raw events: never the visits table;
	// product dimensions read ecommerce_items).
	for _, d := range cat.Dimensions() {
		// Tracking extensions (tracking.go): per-action dimensions, and visit_props.* computed per visit like exit_page.
		tracking := []string{"search_keyword", "search_no_result", "search_category", "content_name", "content_piece",
			"content_target", "lcp_rating", "inp_rating", "cls_rating", "user_id",
			"os_version", "device_model", // Client Hints (tracking.md §10): read from events, so history shows
			"exception_type", "exception_fingerprint", "exception_source", "exception_release", "exception_env", "exception_route", "network_type", "sdk", // apps.go: per action
			"signed_in", "scroll_depth"} // per-visit aggregates of user_id / scroll reports, not in the visits table
		if strings.HasPrefix(d.ID, "props.") || strings.HasPrefix(d.ID, "visit_props.") || strings.HasPrefix(d.ID, "product_") ||
			slices.Contains(tracking, d.ID) ||
			slices.Contains([]string{"page", "url", "title", "host", "event_name", "page_status", "exit_page", "consent"}, d.ID) {
			continue
		}
		tests = append(tests, tc{"by " + d.ID, q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.SiteIDs, q.Dimensions = []uint32{1, 2}, []string{d.ID}
		})})
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Sort by every column but the metrics' ties: dimensions and date first, then all metrics.
			for _, d := range tt.q.Dimensions {
				tt.q.Sort = append(tt.q.Sort, semantic.Sort{Field: d})
			}
			if tt.q.Interval != "" {
				tt.q.Sort = append([]semantic.Sort{{Field: "date"}}, tt.q.Sort...)
			}
			if sql, _, err := cat.Compile(1, tt.q); err != nil || !strings.Contains(sql, "FROM visits FINAL") {
				t.Fatalf("not compiled to the visits table: %v %s", err, sql)
			}
			want, err := raw.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: tt.q.SiteIDs}, tt.q)
			if err != nil {
				t.Fatal(err)
			}
			got, err := fast.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: tt.q.SiteIDs}, tt.q)
			if err != nil {
				t.Fatal(err)
			}
			if len(want.Rows) == 0 || want.Rows[0][len(want.Rows[0])-len(all)] == uint64(0) {
				t.Fatalf("no visits in the raw result: %v", want.Rows)
			}
			if !reflect.DeepEqual(got.Rows, want.Rows) {
				t.Errorf("rows differ:\n got %v\nwant %v", got.Rows, want.Rows)
			}
			if !reflect.DeepEqual(got.Totals, want.Totals) {
				t.Errorf("totals differ:\n got %v\nwant %v", got.Totals, want.Totals)
			}
		})
	}

	// One number per metric: visitors, visits and pageviews alone, next to bounce_rate, and as the totals row of a
	// channel breakdown agree, also when visits cross the range's edge (the bug: Explorer "Visitors by channel" total
	// 3,744 vs the Overview KPI 3,743, event mode vs session mode).
	t.Run("one number per metric", func(t *testing.T) {
		start := time.Date(2026, 1, 28, 23, 0, 0, 0, time.UTC) // 2026-01-29 00:00 in Berlin
		var crossing uint64
		if err := db.Conn.QueryRow(ctx, "SELECT count() FROM (SELECT session_id FROM events WHERE org_id = 1 AND site_id = 1"+
			" GROUP BY session_id HAVING min(ts) < ? AND max(ts) >= ?)", start, start).Scan(&crossing); err != nil {
			t.Fatal(err)
		}
		if crossing == 0 {
			t.Fatal("no visit crosses the range start: the check proves nothing")
		}
		counts := []string{"visitors", "visits", "pageviews"}
		run := func(e *semantic.Engine, metrics, dims []string) map[string]any {
			t.Helper()
			res, err := e.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1},
				From: "2026-01-29", To: "2026-02-02", Timezone: "Europe/Berlin", Metrics: metrics, Dimensions: dims, Totals: true})
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]any{}
			for _, m := range counts {
				out[m] = res.Totals[m]
			}
			return out
		}
		want := run(fast, append(slices.Clone(counts), "bounce_rate"), nil) // the Overview KPIs
		for name, got := range map[string]map[string]any{
			"alone":                  run(fast, counts, nil),
			"by channel":             run(fast, counts, []string{"channel"}),
			"by channel, raw":        run(raw, counts, []string{"channel"}),
			"by country with bounce": run(fast, append(slices.Clone(counts), "bounce_rate"), []string{"country"}),
		} {
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: totals %v, want %v (as next to bounce_rate)", name, got, want)
			}
		}
	})
}
