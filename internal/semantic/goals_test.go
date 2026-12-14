package semantic

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

func testGoals() []sites.Goal {
	v := 9.5
	return []sites.Goal{
		{ID: 1, SiteID: 1, Name: "Signup page", MatchType: sites.MatchPathEquals, MatchValue: "/signup"},
		{ID: 2, SiteID: 1, Name: "Signup event", MatchType: sites.MatchEventName, MatchValue: "x' OR 1=1 --", Value: &v},
		{ID: 3, SiteID: 1, Name: "Docs", MatchType: sites.MatchPathStartsWith, MatchValue: "/docs", Archived: true},
		{ID: 4, SiteID: 2, Name: "Other site", MatchType: sites.MatchPathContains, MatchValue: "/x"},
	}
}

func TestCompileGoals(t *testing.T) {
	cat := DefaultCatalog()
	const (
		g1   = "(site_id = ? AND type = 'pageview' AND path = ?)"
		g2   = "(site_id = ? AND type = 'event' AND name = ?)"
		g3   = "(site_id = ? AND type = 'pageview' AND startsWith(path, ?))"
		g4   = "(site_id = ? AND type = 'pageview' AND position(path, ?) > 0)"
		any1 = g1 + " OR " + g2 // active goals of site 1 (goal 3 is archived)
		src  = " FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ?"
	)
	a1 := []any{uint32(1), "/signup"}
	a2 := []any{uint32(1), "x' OR 1=1 --"}
	cat2 := func(xs ...[]any) []any {
		var out []any
		for _, x := range xs {
			out = append(out, x...)
		}
		return out
	}
	day := func(site uint32) []any {
		return []any{uint32(7), site, utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")}
	}
	visits := []any{uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")}
	tests := []struct {
		name     string
		q        Query
		wantSQL  string
		wantArgs []any
	}{
		{
			// host is per action: event mode (any per-visit query is counted in session mode, perVisit).
			name: "event mode: conversions and rate over all active goals, values bound",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Dimensions: []string{"host"},
				Metrics: []string{"conversions", "conversion_rate"}},
			wantSQL: "SELECT host AS d0, uniqIf(session_id, " + any1 + ") AS m0, round(100 * uniqIf(session_id, " + any1 + ") / greatest(uniqIf(session_id, session_id != 0), 1), 1) AS m1" +
				src + " GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: cat2(a1, a2, a1, a2, day(1)),
		},
		{
			name: "event mode: per goal by host, revenue = value x conversions",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Dimensions: []string{"host"},
				Metrics: []string{"goal:2:conversions", "goal:2:revenue", "goal:3:conversions"}},
			wantSQL: "SELECT host AS d0, uniqIf(session_id, " + g2 + ") AS m0, round(toFloat64(uniqIf(session_id, " + g2 + ")) * 9.5, 2) AS m1, uniqIf(session_id, " + g3 + ") AS m2" +
				src + " GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: cat2(a2, a2, []any{uint32(1), "/docs"}, day(1)),
		},
		{
			name: "event mode: page-scoped rate divides by visits with a pageview",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Dimensions: []string{"page"},
				Metrics: []string{"goal:1:conversion_rate"}},
			wantSQL:  "SELECT path AS d0, round(100 * uniqIf(session_id, " + g1 + ") / greatest(uniqIf(session_id, type = 'pageview'), 1), 1) AS m0" + src + " GROUP BY d0 HAVING countIf(type = 'pageview') > 0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: cat2(a1, day(1)),
		},
		{
			name: "site without goals: conversions is 0",
			q:    Query{SiteIDs: []uint32{3}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"conversions"}},
			wantSQL: "SELECT countIf(g0 > 0) AS m0 FROM (" + inner + ", countIf((0)) AS g0" + src +
				" AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ?) ORDER BY m0 DESC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(3), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")},
		},
		{
			name: "multi-site: each goal keeps its own site",
			q: Query{SiteIDs: []uint32{1, 2}, From: "2026-01-01", To: "2026-01-01", Dimensions: []string{"host"},
				Metrics: []string{"conversions", "goal:4:conversions"}},
			wantSQL: "SELECT host AS d0, uniqIf(session_id, " + any1 + " OR " + g4 + ") AS m0, uniqIf(session_id, " + g4 + ") AS m1" +
				" FROM events WHERE org_id = ? AND site_id IN (?, ?) AND ts >= ? AND ts < ? GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: cat2(a1, a2, []any{uint32(2), "/x"}, []any{uint32(2), "/x"},
				[]any{uint32(7), uint32(1), uint32(2), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")}),
		},
		{
			name: "session mode: per-visit goal columns, shared per goal, counters follow positive filters",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"bounce_rate", "conversions", "goal:2:conversions", "goal:2:revenue", "conversion_rate"},
				Filters: []Filter{{Dimension: "page", Op: "eq", Values: []string{"/a"}}}},
			wantSQL: "SELECT round(100 * countIf(s_actions = 1) / count(), 1) AS m0, countIf(g0 > 0) AS m1, countIf(g1 > 0) AS m2," +
				" round(toFloat64(countIf(g1 > 0)) * 9.5, 2) AS m3, round(100 * countIf(g0 > 0) / greatest(count(), 1), 1) AS m4 FROM (" + innerMatch("path = ?") +
				", countIf((" + any1 + ") AND (path = ?)) AS g0, countIf((" + g2 + ") AND (path = ?)) AS g1" + src +
				" AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ? AND countIf(type = 'pageview' AND path = ?) > 0) ORDER BY m0 DESC LIMIT 100",
			wantArgs: cat2([]any{"/a", "/a", "/a", "/a", "/a", "/a", "/a", "/a"}, a1, a2, []any{"/a"}, a2, []any{"/a"}, visits, []any{"/a"}),
		},
		{
			name: "session mode with a visit dimension and interval",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Interval: "day",
				Metrics: []string{"avg_visit_duration", "goal:1:conversions"}, Dimensions: []string{"entry_page"}},
			wantSQL: "SELECT toDate(s_start, 'UTC') AS t, d0, round(sum(round(s_dur * 1000)) / count() / 1000) AS m0, countIf(g0 > 0) AS m1 FROM (" + inner +
				", countIf((" + g1 + ")) AS g0, any(entry_path) AS d0" + src +
				" AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ?) GROUP BY t, d0 ORDER BY t ASC LIMIT 100",
			wantArgs: cat2(a1, visits),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sql, args, err := cat.Compile(7, tc.q, testGoals()...)
			if err != nil {
				t.Fatal(err)
			}
			if sql != tc.wantSQL {
				t.Errorf("sql =\n%s\nwant\n%s", sql, tc.wantSQL)
			}
			if !reflect.DeepEqual(args, tc.wantArgs) {
				t.Errorf("args =\n%#v\nwant\n%#v", args, tc.wantArgs)
			}
			if strings.Contains(sql, "OR 1=1") || strings.Contains(sql, "/signup") {
				t.Error("match values must be bound, not inlined")
			}
		})
	}
}

func TestCompileGoalRejects(t *testing.T) {
	cat := DefaultCatalog()
	for _, m := range []string{"goal:4:conversions", "goal:99:conversions", "goal:1:visits", "goal:x:conversions", "goal:1", "goal:-1:revenue", "goal:"} {
		_, _, err := cat.Compile(7, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{m}}, testGoals()...)
		if !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", m, err)
		}
	}
	// Without goal definitions conversions still compiles (0); goal ids are unknown.
	if _, _, err := cat.Compile(7, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"conversions"}}); err != nil {
		t.Errorf("conversions without goals: %v", err)
	}
}

type fakeGoalSource struct {
	calls int
	goals []sites.Goal
}

func (f *fakeGoalSource) ListGoalsByOrg(context.Context, uint32) ([]sites.Goal, error) {
	f.calls++
	return f.goals, nil
}

func TestEngineGoalCache(t *testing.T) {
	src := &fakeGoalSource{goals: testGoals()[:1]}
	e := NewEngine(nil, DefaultCatalog(), time.Second)
	if g, err := e.goalsFor(t.Context(), 7, Query{Metrics: []string{"visitors"}}); g != nil || err != nil {
		t.Fatalf("no goal source: %v, %v", g, err)
	}
	e.UseGoals(src, time.Minute)
	ctx := t.Context()
	get := func(metrics ...string) []sites.Goal {
		t.Helper()
		g, err := e.goalsFor(ctx, 7, Query{Metrics: metrics})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if get("visitors") != nil || src.calls != 0 {
		t.Fatal("queries without goal metrics must not load goals")
	}
	get("conversions")
	get("conversion_rate", "goal:1:conversions")
	if src.calls != 1 {
		t.Fatalf("calls = %d, want 1 (cached)", src.calls)
	}
	src.goals = testGoals() // goal 2 created by another process
	if g := get("goal:2:revenue"); len(g) != 4 || src.calls != 2 {
		t.Fatalf("unknown goal id must reload once: %d goals, %d calls", len(g), src.calls)
	}
	e.ForgetGoals(7)
	get("conversions")
	if src.calls != 3 {
		t.Fatalf("calls = %d after ForgetGoals, want 3", src.calls)
	}
}
