package semantic

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCompileTransitions(t *testing.T) {
	c := DefaultCatalog()
	q := TransitionsQuery{Page: "/pricing", From: "2026-01-01", To: "2026-01-01", Timezone: "Europe/Berlin", Filters: []Filter{
		{Dimension: "country", Op: "eq", Values: []string{"x') OR 1=1 --"}},
		{Dimension: "page", Op: "eq", Values: []string{"/blog"}},
		{Dimension: "event_name", Op: "neq", Values: []string{"spam"}},
		{Dimension: "exit_page", Op: "in", Values: []string{"/a", "/b"}},
	}}
	sql, args, err := c.compileTransitions(7, []uint32{3}, q)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(sql, "?"); n != len(args) {
		t.Fatalf("%d placeholders, %d args", n, len(args))
	}
	for _, want := range []string{
		"session_id IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type = 'pageview' AND path = ?)",
		" AND country = ?",
		"session_id IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type = 'pageview' AND path = ?)",
		"session_id NOT IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND name = ?)",
		"HAVING argMaxIf(path, ts, type = 'pageview') IN (?, ?))",
		"WHERE type = 'pageview' AND path = ? AND ts >= ? AND ts < ?",
		"LIMIT 10 BY side, kind, sub",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("SQL lacks %q:\n%s", want, sql)
		}
	}
	// Berlin day, neighbours a day around it; the focus window is the day itself.
	if args[0] != uint32(7) || args[1] != uint32(3) || args[2] != utc("2025-12-30T23:00:00Z") || args[3] != utc("2026-01-02T23:00:00Z") ||
		args[6] != utc("2025-12-31T23:00:00Z") || args[7] != utc("2026-01-01T23:00:00Z") || args[8] != "/pricing" {
		t.Errorf("scope args = %v", args[:9])
	}
	if tail := args[len(args)-3:]; tail[0] != "/pricing" || tail[1] != utc("2025-12-31T23:00:00Z") {
		t.Errorf("focus args = %v", tail)
	}
	for _, a := range args {
		if s, ok := a.(string); ok && strings.Contains(sql, s) {
			t.Errorf("value %q inlined into SQL", s)
		}
	}
}

func TestCompileTransitionsRejects(t *testing.T) {
	ok := TransitionsQuery{Page: "/", From: "2026-01-01", To: "2026-01-31"}
	for name, mut := range map[string]func(*TransitionsQuery){
		"no page":     func(q *TransitionsQuery) { q.Page = "" },
		"long page":   func(q *TransitionsQuery) { q.Page = "/" + strings.Repeat("a", maxValueLen) },
		"range":       func(q *TransitionsQuery) { q.To = "2027-02-01" },
		"timezone":    func(q *TransitionsQuery) { q.Timezone = "Mars/Base'" },
		"limit":       func(q *TransitionsQuery) { q.Limit = TransitionsMaxLimit + 1 },
		"negative":    func(q *TransitionsQuery) { q.Limit = -1 },
		"unknown dim": func(q *TransitionsQuery) { q.Filters = []Filter{{Dimension: "nope", Op: "eq", Values: []string{"x"}}} },
		"bad op": func(q *TransitionsQuery) {
			q.Filters = []Filter{{Dimension: "page", Op: "regex", Values: []string{"x"}}}
		},
		"many values": func(q *TransitionsQuery) {
			q.Filters = []Filter{{Dimension: "page", Op: "eq", Values: []string{"a", "b"}}}
		},
		"too many filt": func(q *TransitionsQuery) { q.Filters = make([]Filter, maxFilters+1) },
	} {
		q := ok
		mut(&q)
		if _, _, err := DefaultCatalog().compileTransitions(1, []uint32{1}, q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", name, err)
		}
	}
	if _, _, err := DefaultCatalog().compileTransitions(1, []uint32{1}, ok); err != nil {
		t.Fatal(err)
	}
}

func TestAssembleTransitions(t *testing.T) {
	rows := []transitionRow{
		{"next", "exit", "", "", 40, 40, 1},
		{"previous", "page", "", "/", 30, 55, 3},
		{"next", "page", "", "/signup", 35, 50, 2},
		{"previous", "entrance", "direct", "", 25, 25, 1},
		{"previous", "page", "", "/features", 20, 55, 3},
		{"next", "page", "", "/docs", 15, 50, 2},
		{"previous", "entrance", "search", "google.com", 15, 20, 2},
		{"next", "outlink", "", "github.com", 10, 10, 1},
	}
	got := assembleTransitions("/pricing", rows)
	want := &Transitions{Page: "/pricing", Pageviews: 100,
		Previous: []TransitionGroup{
			{Kind: "page", Count: 55, Share: 0.55, Items: []TransitionItem{{"/", 30, 0.3}, {"/features", 20, 0.2}}, Others: 5, OthersCount: 1},
			{Kind: "entrance", Channel: "direct", Count: 25, Share: 0.25, Items: []TransitionItem{}, Others: 25, OthersCount: 1},
			{Kind: "entrance", Channel: "search", Count: 20, Share: 0.2, Items: []TransitionItem{{"google.com", 15, 0.15}}, Others: 5, OthersCount: 1},
		},
		Next: []TransitionGroup{
			{Kind: "page", Count: 50, Share: 0.5, Items: []TransitionItem{{"/signup", 35, 0.35}, {"/docs", 15, 0.15}}},
			{Kind: "outlink", Count: 10, Share: 0.1, Items: []TransitionItem{{"github.com", 10, 0.1}}},
			{Kind: "exit", Count: 40, Share: 0.4, Items: []TransitionItem{}, Others: 40, OthersCount: 1},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if e := assembleTransitions("/x", nil); e.Pageviews != 0 || e.Previous == nil || e.Next == nil {
		t.Errorf("empty = %+v", e)
	}
}

func TestCompileExitPage(t *testing.T) {
	c := DefaultCatalog()
	sql, args, err := c.Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
		Metrics: []string{"visits"}, Dimensions: []string{"exit_page"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "argMaxIf(path, ts, type = 'pageview') AS d0") || strings.Contains(sql, "FROM visits") {
		t.Errorf("exit_page dimension: %s", sql)
	}
	if strings.Count(sql, "?") != len(args) {
		t.Errorf("%d placeholders, %d args", strings.Count(sql, "?"), len(args))
	}
	// As a filter it selects visits in event mode too, so page breakdowns keep working.
	sql, args, err = c.Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
		Metrics: []string{"pageviews"}, Dimensions: []string{"page"}, Filters: []Filter{{Dimension: "exit_page", Op: "eq", Values: []string{"/x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	want := "session_id IN (SELECT session_id FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? GROUP BY session_id HAVING argMaxIf(path, ts, type = 'pageview') = ?)"
	if !strings.Contains(sql, want) || strings.Count(sql, "?") != len(args) || args[len(args)-1] != "/x" {
		t.Errorf("exit_page filter: %s %v", sql, args)
	}
	if args[len(args)-3] != utc("2025-12-31T00:00:00Z") {
		t.Errorf("visit window starts %v, want a day before the range", args[len(args)-3])
	}
}

// A user_id filter is visitor-level: without visits:read Transitions refuses it before anything runs (as Paths).
func TestTransitionsScope(t *testing.T) {
	e := NewEngine(nil, DefaultCatalog(), 0)
	q := TransitionsQuery{Page: "/", From: "2026-03-01", To: "2026-03-31", Timezone: "UTC",
		Filters: []Filter{{Dimension: "user_id", Op: "starts_with", Values: []string{"a"}}}}
	if _, err := e.Transitions(t.Context(), Scope{OrgID: 1, SiteIDs: []uint32{3}}, q); !errors.Is(err, ErrVisitorLevel) {
		t.Errorf("visitor-level filter without visits:read: err = %v, want ErrVisitorLevel", err)
	}
	if _, err := e.Transitions(t.Context(), Scope{OrgID: 1}, q); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("no sites: err = %v, want ErrInvalidQuery", err)
	}
}
