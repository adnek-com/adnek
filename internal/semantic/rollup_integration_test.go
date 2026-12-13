//go:build integration

package semantic_test

import (
	"errors"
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

// TestIntegrationRollupEquivalence runs event-mode and session-mode queries through the raw path and through the
// default engine after the daily rollup was computed, and requires identical rows and totals (no tolerance): in UTC
// and in zones whose days split UTC days (edges read live), by day/week/month, by every rollup dimension and by site.
// Site 1 is in Europe/Berlin: its local days are computed too (UseSiteZones), so its reports by day and week in
// Berlin are served, also across the DST change of 2026-03-29 (a 23-hour day).
// Then it changes data under the rollup (a late block, a GDPR erasure, retention, a site deletion) and requires the
// same again before and after the next refresh: outdated days must read live.
func TestIntegrationRollupEquivalence(t *testing.T) {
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
	g := benchdata.New(11, sites, []float64{1, 1.0 / 4, 1.0 / 9})
	first := time.Date(2026, 1, 27, 0, 0, 0, 0, time.UTC) // 2026-01-27 .. 2026-02-04, across a month boundary
	visits := func(first time.Time, n int, days int) []event.Event {
		var evs []event.Event
		for i := range n {
			v := g.Visit()
			day := g.Intn(days)
			at := first.AddDate(0, 0, day).Add(time.Duration(g.Hour())*time.Hour + time.Duration(g.Intn(3600))*time.Second +
				time.Duration(g.Intn(1000))*time.Millisecond)
			switch i % 8 {
			case 0: // across a UTC midnight
				at = first.AddDate(0, 0, day+1).Add(-time.Duration(1+g.Intn(600)) * time.Second)
			case 1: // across a Berlin/Kolkata midnight
				at = first.AddDate(0, 0, day).Add([]time.Duration{23 * time.Hour, 18*time.Hour + 30*time.Minute}[g.Intn(2)] -
					time.Duration(1+g.Intn(600))*time.Second)
			}
			evs = g.Events(&v, at, benchdata.VisitorID(&v, day), dev, evs)
		}
		slices.SortFunc(evs, func(a, b event.Event) int { return a.Timestamp.Compare(b.Timestamp) })
		return evs
	}
	write := func(evs []event.Event) {
		for b := range slices.Chunk(evs, 400) { // like the worker: visits split across insert blocks
			if err := db.WriteEvents(ctx, b); err != nil {
				t.Fatal(err)
			}
		}
	}
	base := slices.Concat(visits(first, 6000, 9), visits(time.Date(2026, 3, 27, 0, 0, 0, 0, time.UTC), 1500, 5)) // + DST
	for i := range 60 {                                                                                          // exceptions without a visit (session_id 0): no traffic, so the rollup still matches
		base = append(base, event.Event{OrgID: 1, SiteID: 1, EventID: uuid.New(), SessionID: 0, VisitorID: uint64(1)<<62 + uint64(i),
			Timestamp: first.Add(time.Duration(i) * 3 * time.Hour), Type: event.TypeException, Name: "TypeError", Channel: "search", Country: "DE"})
	}
	t.Logf("written %d events", len(base))
	write(base)
	t.Log("write done")

	raw := semantic.NewEngine(db.Conn, semantic.DefaultCatalog().RawOnly(), time.Minute)
	fast := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	fast.UseSiteZones(orgSites{{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 2, OrgID: 1, Timezone: "UTC"}, {ID: 3, OrgID: 1}})
	now := time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
	refresh := func() {
		t.Helper()
		start := time.Now()
		if n, err := fast.RefreshRollups(ctx, now); err != nil || n == 0 {
			t.Fatalf("refresh: %d days, %v", n, err)
		} else {
			t.Logf("refresh: %d days in %s", n, time.Since(start))
		}
	}
	refresh()

	evMetrics := []string{"visitors", "visits", "pageviews", "events", "outlinks", "downloads", "views_per_visit"}
	sessMetrics := append(slices.Clone(evMetrics), "bounce_rate", "avg_visit_duration")
	rollupDims := []string{"channel", "country", "device_type", "os", "browser", "entry_page", "referrer_host", "utm_source", "utm_medium", "utm_campaign"}
	type tc struct {
		name   string
		q      semantic.Query
		served bool // the rollup serves it (else it must decline and still match)
	}
	var tests []tc
	for _, mode := range []struct {
		name    string
		metrics []string
		dims    []string // served by the rollup (semantic.rollupDims)
	}{
		{"counts", evMetrics, rollupDims}, // counts alone are counted per visit too (semantic.perVisit)
		{"sessions", sessMetrics, rollupDims},
	} {
		q := func(from, to, tz string, mut func(*semantic.Query)) semantic.Query {
			q := semantic.Query{SiteIDs: []uint32{1}, From: from, To: to, Timezone: tz, Metrics: mode.metrics, Limit: 10000, Totals: true}
			if mut != nil {
				mut(&q)
			}
			return q
		}
		add := func(name string, served bool, q semantic.Query) {
			tests = append(tests, tc{mode.name + " " + name, q, served})
		}
		add("all days", true, q("2026-01-27", "2026-02-04", "", nil))
		add("month boundary", true, q("2026-01-31", "2026-02-01", "", nil))
		add("Berlin", true, q("2026-01-28", "2026-02-02", "Europe/Berlin", nil))
		add("Kolkata (+05:30)", true, q("2026-01-28", "2026-02-02", "Asia/Kolkata", nil))
		add("New York", true, q("2026-01-28", "2026-02-02", "America/New_York", nil))
		add("by day", true, q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) { q.Interval = "day" }))
		add("by week", true, q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) { q.Interval = "week" }))
		add("by month and channel", true, q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.Interval, q.Dimensions = "month", []string{"channel"}
		}))
		add("all sites by site", true, q("2026-01-27", "2026-02-04", "Europe/Berlin", func(q *semantic.Query) {
			q.SiteIDs, q.Dimensions = []uint32{1, 2, 3}, []string{"site"}
		}))
		add("by day in Berlin", true, q("2026-01-28", "2026-02-02", "Europe/Berlin", func(q *semantic.Query) { q.Interval = "day" }))
		add("Jan by day in Berlin", true, q("2026-01-27", "2026-02-04", "Europe/Berlin", func(q *semantic.Query) { q.Interval = "day" }))
		add("DST by day in Berlin", true, q("2026-03-27", "2026-03-31", "Europe/Berlin", func(q *semantic.Query) { q.Interval = "day" }))
		add("DST by week and channel in Berlin", true, q("2026-03-23", "2026-04-05", "Europe/Berlin", func(q *semantic.Query) {
			q.Interval, q.Dimensions = "week", []string{"channel"}
		}))
		add("DST in Berlin by site", true, q("2026-03-28", "2026-03-30", "Europe/Berlin", func(q *semantic.Query) { q.Dimensions = []string{"site"} }))
		add("by day in Kolkata (declined)", false, q("2026-01-28", "2026-02-02", "Asia/Kolkata", func(q *semantic.Query) { q.Interval = "day" }))
		add("two sites by day in Berlin (declined)", false, q("2026-01-28", "2026-02-02", "Europe/Berlin", func(q *semantic.Query) {
			q.SiteIDs, q.Interval = []uint32{1, 3}, "day" // site 3 is in UTC
		}))
		add("filtered (declined)", false, q("2026-01-27", "2026-02-04", "", func(q *semantic.Query) {
			q.Filters = []semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}}
		}))
		for _, d := range []string{"page", "title", "entry_page", "referrer_host", "channel", "utm_source", "utm_campaign", "country",
			"city", "device_type", "os", "os_version", "device_model", "browser", "screen", "language"} {
			add("by "+d, slices.Contains(mode.dims, d), q("2026-01-27", "2026-02-04", "Asia/Kolkata", func(q *semantic.Query) {
				q.SiteIDs, q.Dimensions = []uint32{1, 2}, []string{d}
			}))
		}
	}

	check := func(t *testing.T, tt tc, wantServed bool) {
		t.Helper()
		q := tt.q
		q.Sort = nil
		for _, d := range q.Dimensions {
			q.Sort = append(q.Sort, semantic.Sort{Field: d})
		}
		if q.Interval != "" {
			q.Sort = append([]semantic.Sort{{Field: "date"}}, q.Sort...)
		}
		if got := semantic.UsesRollup(ctx, fast, 1, q); got != wantServed {
			t.Fatalf("rollup serves it = %v, want %v", got, wantServed)
		}
		s := semantic.Scope{OrgID: 1, SiteIDs: q.SiteIDs}
		want, err := raw.Run(ctx, s, q)
		got, ferr := fast.Run(ctx, s, q)
		if errors.Is(err, semantic.ErrInvalidQuery) && errors.Is(ferr, semantic.ErrInvalidQuery) {
			return // e.g. a per-action dimension with session metrics: rejected by both
		}
		if err != nil || ferr != nil {
			t.Fatal(err, ferr)
		}
		if len(want.Rows) == 0 {
			t.Fatal("empty raw result")
		}
		if !reflect.DeepEqual(got.Rows, want.Rows) {
			t.Errorf("rows differ:\n got %v\nwant %v", got.Rows, want.Rows)
		}
		if !reflect.DeepEqual(got.Totals, want.Totals) {
			t.Errorf("totals differ:\n got %v\nwant %v", got.Totals, want.Totals)
		}
	}
	run := func(stage string, served func(tc) bool) {
		for _, tt := range tests {
			// After the first stage, one breakdown per mode is enough: the changes outdate whole days, not dimensions.
			if rest := tt.name[strings.Index(tt.name, " ")+1:]; stage != "computed" && strings.HasPrefix(rest, "by ") &&
				!slices.Contains([]string{"by day", "by week", "by channel"}, rest) {
				continue
			}
			t.Run(stage+"/"+tt.name, func(t *testing.T) { check(t, tt, served(tt)) })
		}
	}
	run("computed", func(tt tc) bool { return tt.served })

	// Changes under the rollup: each outdates some days, which must read live until the next refresh.
	late := visits(first, 300, 1) // 2026-01-27 (and its midnight), long after the day was computed
	write(late)
	var erase []uint64
	for _, e := range slices.Concat(late[:200], base[3000:3300]) { // late visits and visits of a day computed before
		if e.SiteID == 1 && !slices.Contains(erase, e.SessionID) {
			erase = append(erase, e.SessionID)
		}
	}
	if err := db.DeleteVisits(ctx, 1, 1, erase, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Retention at a UTC midnight: a cutoff within a day deletes events by ts but visit rows by start, so the raw and
	// the sessions-table path already differ for visits across the cutoff.
	if _, err := db.DeleteEventsBefore(ctx, 1, 2, time.Date(2026, 1, 29, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	run("late, erased, retention", func(tt tc) bool { return tt.served })
	refresh()
	run("recomputed", func(tt tc) bool { return tt.served })
	if err := db.DeleteSiteEvents(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	run("site deleted", func(tt tc) bool { return tt.served })
}
