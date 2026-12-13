package semantic

import (
	"reflect"
	"testing"
	"time"
)

// The rollup re-implements these live expressions over stored aggregates (rollupAggs, rollupMetrics): a change here
// must change rollup.go too (and rollup_integration_test.go proves the pair equal).
func TestRollupMirrorsMetricExpressions(t *testing.T) {
	want := map[string][3]string{ // expr, pageExpr, sessionExpr
		"visitors":           {"uniqIf(visitor_id, session_id != 0)", "uniqIf(visitor_id, type = 'pageview')", "uniq(s_visitor)"},
		"visits":             {"uniqIf(session_id, session_id != 0)", "uniqIf(session_id, type = 'pageview')", "count()"},
		"pageviews":          {"countIf(type = 'pageview')", "", "sum(s_pv)"},
		"events":             {"countIf(type = 'event')", "", "sum(s_ev)"},
		"outlinks":           {"countIf(type = 'outlink')", "", "sum(s_ol)"},
		"downloads":          {"countIf(type = 'download')", "", "sum(s_dl)"},
		"bounce_rate":        {"", "", "round(100 * countIf(s_actions = 1) / count(), 1)"},
		"avg_visit_duration": {"", "", "round(sum(round(s_dur * 1000)) / count() / 1000)"},
		"views_per_visit": {"round(countIf(type = 'pageview') / greatest(uniqIf(session_id, session_id != 0), 1), 2)",
			"round(countIf(type = 'pageview') / greatest(uniqIf(session_id, type = 'pageview'), 1), 2)",
			"round(sum(s_pv) / greatest(count(), 1), 2)"},
	}
	c := DefaultCatalog()
	for id, w := range want {
		m := c.metricByID[id]
		if got := [3]string{m.expr, m.pageExpr, m.sessionExpr}; got != w {
			t.Errorf("%s = %q, want %q: update rollup.go", id, got, w)
		}
		if _, ok := rollupMetrics[id]; !ok {
			t.Errorf("%s is not rolled up", id)
		}
	}
	for _, id := range rollupDims {
		d, ok := c.dimByID[id]
		if !ok || d.agg != "" || d.visit != "" || d.rows != "" || !d.session || d.page {
			t.Errorf("dimension %q cannot be rolled up", id)
		}
	}
}

func TestRollupPlan(t *testing.T) {
	c := DefaultCatalog()
	base := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-30", Metrics: []string{"visitors", "pageviews"}}
	tests := []struct {
		name   string
		mut    func(*Query)
		served bool
	}{
		{"totals", nil, true},
		{"session KPIs", func(q *Query) { q.Metrics = []string{"visitors", "bounce_rate", "avg_visit_duration"} }, true},
		{"visitors by channel", func(q *Query) { q.Dimensions = []string{"channel"} }, true},
		{"by site", func(q *Query) { q.Dimensions = []string{"site"} }, true},
		{"bounce rate by channel in Berlin", func(q *Query) {
			q.Metrics, q.Dimensions, q.Timezone = []string{"bounce_rate"}, []string{"channel"}, "Europe/Berlin"
		}, true},
		{"by day in UTC", func(q *Query) { q.Interval = "day" }, true},
		{"by day in Berlin", func(q *Query) { q.Interval, q.Timezone = "day", "Europe/Berlin" }, false},
		{"by hour", func(q *Query) { q.Interval = "hour" }, false},
		{"filter", func(q *Query) { q.Filters = []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}} }, false},
		{"two dimensions", func(q *Query) { q.Dimensions = []string{"channel", "country"} }, false},
		{"os_version", func(q *Query) { q.Dimensions = []string{"os_version"} }, false},
		{"device_model", func(q *Query) { q.Dimensions = []string{"device_model"} }, false},
		{"by page (not rolled up)", func(q *Query) { q.Dimensions = []string{"page"} }, false},
		{"exit page", func(q *Query) { q.Dimensions, q.Metrics = []string{"exit_page"}, []string{"visits"} }, false},
		{"goal metric", func(q *Query) { q.Metrics = []string{"conversions"} }, false},
		{"per-action metric", func(q *Query) { q.Metrics = []string{"avg_time_on_page"} }, false},
		{"duplicate metric", func(q *Query) { q.Metrics = []string{"visitors", "visitors"} }, false},
		{"less than a UTC day", func(q *Query) { q.From, q.To, q.Timezone = "2026-01-01", "2026-01-01", "Europe/Berlin" }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := base
			if tt.mut != nil {
				tt.mut(&q)
			}
			if _, ok := c.rollupPlan(q); ok != tt.served {
				t.Errorf("served = %v, want %v", ok, tt.served)
			}
		})
	}
	if _, ok := c.RawOnly().rollupPlan(base); ok {
		t.Error("the raw catalog must never read the rollup")
	}
}

func TestLiveRanges(t *testing.T) {
	d := func(s string) time.Time { return utc(s + "T00:00:00Z") }
	start, end := utc("2026-01-01T23:00:00Z"), utc("2026-01-06T23:00:00Z") // Berlin 2026-01-02 .. 2026-01-06
	served := []servedDay{{start: d("2026-01-02")}, {start: d("2026-01-03")}, {start: d("2026-01-05")}}
	got := liveRanges(start, end, served, rollupPlan{}.next)
	want := [][2]time.Time{{start, d("2026-01-02")}, {d("2026-01-04"), d("2026-01-05")}, {d("2026-01-06"), end}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("liveRanges = %v, want %v", got, want)
	}
	if got, want := dayRanges([]time.Time{d("2026-01-02"), d("2026-01-03"), d("2026-01-05")}), [][2]time.Time{{d("2026-01-02"), d("2026-01-04")}, {d("2026-01-05"), d("2026-01-06")}}; !reflect.DeepEqual(got, want) {
		t.Errorf("dayRanges = %v, want %v", got, want)
	}
}

// TestLocalDays: local days of a zone (rollup.go) on the Berlin DST change of 2026-03-29 (23 hours) and the token days
// that cover them.
func TestLocalDays(t *testing.T) {
	c := DefaultCatalog()
	q := Query{SiteIDs: []uint32{1}, From: "2026-03-28", To: "2026-03-30", Timezone: "Europe/Berlin", Interval: "day",
		Metrics: []string{"visits", "bounce_rate"}}
	if _, ok := c.rollupPlan(q); ok {
		t.Error("UTC plan served Berlin buckets")
	}
	p, ok := c.rollupPlanIn(q, true)
	if !ok || p.key() != "s@Europe/Berlin" {
		t.Fatalf("local plan = %+v, %v", p, ok)
	}
	var starts []string
	for d := p.lo; d.Before(p.hi); d = p.next(d) {
		starts = append(starts, d.Format(time.RFC3339)+" "+p.date(d).Format(dateLayout))
	}
	want := []string{"2026-03-27T23:00:00Z 2026-03-28", "2026-03-28T23:00:00Z 2026-03-29", "2026-03-29T22:00:00Z 2026-03-30"}
	if !reflect.DeepEqual(starts, want) {
		t.Errorf("local days = %v, want %v", starts, want)
	}
	if _, ok := c.rollupPlanIn(Query{SiteIDs: []uint32{1}, From: "2026-03-28", To: "2026-03-30", Metrics: []string{"visits"}}, true); ok {
		t.Error("local plan for UTC")
	}
	day := func(s string) time.Time { return utc(s + "T00:00:00Z") }
	ls, le := utc("2026-03-28T23:00:00Z"), utc("2026-03-29T22:00:00Z")
	if got, want := tokenDays(rollupEvent, ls, le), []time.Time{day("2026-03-28"), day("2026-03-29")}; !reflect.DeepEqual(got, want) {
		t.Errorf("event token days = %v", got)
	}
	if got := tokenDays(rollupSession, ls, le); len(got) != 4 || !got[0].Equal(day("2026-03-27")) || !got[3].Equal(day("2026-03-30")) {
		t.Errorf("session token days = %v", got)
	}
	if got := tokenDays(rollupSession, day("2026-03-10"), day("2026-03-11")); len(got) != 3 || !got[0].Equal(day("2026-03-09")) {
		t.Errorf("UTC session token days = %v", got)
	}
}
