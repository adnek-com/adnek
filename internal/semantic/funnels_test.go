package semantic

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestCompileFunnel(t *testing.T) {
	c := DefaultCatalog()
	def := sites.FunnelDefinition{Steps: []sites.FunnelStep{
		{Type: sites.MatchPathEquals, Value: "/"}, {Type: sites.StepGoal, Value: "7"}, {Type: sites.MatchEventName, Value: "signup"},
	}}
	if err := def.Validate(); err != nil {
		t.Fatal(err)
	}
	goals := []sites.Goal{{ID: 7, SiteID: 3, MatchType: sites.MatchPathStartsWith, MatchValue: "/pricing"}}
	filters := []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}, {Dimension: "page", Op: "neq", Values: []string{"/x"}}}

	for _, tc := range []struct {
		name  string
		mode  string
		win   int
		strct bool
		bd    string
		want  []string
	}{
		{"visit", sites.FunnelSameVisit, 0, false, "", []string{"GROUP BY grp HAVING first >= ?", "mask > 0)", "notEmpty(acc.2[i - 1]) AND 1,", "quantileExactIf(0.5)(toFloat64(times[3] - times[1]), level >= 3)"}},
		{"strict window breakdown", sites.FunnelSameVisit, 1800, true, "channel",
			[]string{"OR type = 'pageview'", "<= 1800000", "emptyArrayInt64()),", "GROUP BY d WITH TOTALS", "argMin(dim, ts)"}},
		{"visitor", sites.FunnelAcrossVisits, 86400, false, "", []string{"SELECT vk AS grp", ") GROUP BY grp)"}},
	} {
		d := def
		d.Mode, d.WindowSeconds, d.StrictOrder = tc.mode, tc.win, tc.strct
		cf, err := c.compileFunnel(1, []uint32{3}, false, d, goals, "2026-11-01", "2026-11-30", "Europe/Berlin", filters, tc.bd)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := strings.Count(cf.sql, "?"); got != len(cf.args) {
			t.Errorf("%s: %d placeholders, %d args", tc.name, got, len(cf.args))
		}
		for _, w := range append(tc.want, "org_id = ?", "session_id NOT IN (SELECT session_id", "startsWith(path, ?)") {
			if !strings.Contains(cf.sql, w) {
				t.Errorf("%s: SQL lacks %q:\n%s", tc.name, w, cf.sql)
			}
		}
		if cf.breakdown != (tc.bd != "") {
			t.Errorf("%s: breakdown = %v", tc.name, cf.breakdown)
		}
	}

	bad := []struct {
		goals []sites.Goal
		bd    string
		f     []Filter
	}{
		{goals: nil}, // unknown goal
		{goals: []sites.Goal{{ID: 7, SiteID: 4, MatchType: sites.MatchPathEquals, MatchValue: "/"}}}, // goal of another site
		{goals: goals, bd: "page"},       // event-level breakdown
		{goals: goals, bd: "exit_page"},  // per-visit aggregate
		{goals: goals, bd: "visit_hour"}, // computed per visit (engagement)
		{goals: goals, f: []Filter{{Dimension: "visit_hour", Op: "eq", Values: []string{"09"}}}}, // visitFilters: no column
		{goals: goals, bd: "nope"},
		{goals: goals, f: []Filter{{Dimension: "nope", Op: "eq", Values: []string{"x"}}}},
	}
	for i, b := range bad {
		if _, err := c.compileFunnel(1, []uint32{3}, false, def, b.goals, "2026-11-01", "2026-11-30", "", b.f, b.bd); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%d: got %v", i, err)
		}
	}
	if _, err := c.compileFunnel(1, []uint32{3}, false, def, goals, "2026-11-30", "2026-11-01", "", nil, ""); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("reversed range: %v", err)
	}
}

func TestCompileFunnelBatch(t *testing.T) {
	c := DefaultCatalog()
	page := func(v ...string) sites.FunnelDefinition {
		d := sites.FunnelDefinition{}
		for _, x := range v {
			d.Steps = append(d.Steps, sites.FunnelStep{Type: sites.MatchPathEquals, Value: x})
		}
		_ = d.Validate()
		return d
	}
	across := page("/", "/b")
	across.Mode, across.WindowSeconds = sites.FunnelAcrossVisits, 3600
	strict := page("/a", "/b", "/c")
	strict.StrictOrder = true
	defs := []sites.FunnelDefinition{page("/", "/x"), across, strict, page("/skip", "/me")}
	cb, err := c.compileFunnelBatch(1, []uint32{3}, false, defs, nil, map[int]bool{3: true}, "2026-11-01", "2026-11-30", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(cb.sql, "?"); got != len(cb.args) {
		t.Errorf("%d placeholders, %d args", got, len(cb.args))
	}
	if len(cb.parts) != 2 || len(cb.parts[0]) != 2 || cb.parts[0][1] != 2 || cb.parts[1][0] != 1 {
		t.Errorf("parts = %v", cb.parts)
	}
	for _, w := range []string{" UNION ALL ", "countIf(l1 >= 3)", "m1 > 0 OR type = 'pageview'", "SELECT vk AS grp"} {
		if !strings.Contains(cb.sql, w) {
			t.Errorf("SQL lacks %q in %s", w, cb.sql)
		}
	}
	if strings.Contains(cb.sql, "/skip") || strings.Contains(cb.sql, "quantile") {
		t.Error("skipped funnel or median in the batch SQL")
	}
}

func TestAssembleFunnel(t *testing.T) {
	def := sites.FunnelDefinition{Steps: []sites.FunnelStep{{Type: "path_equals", Value: "/"}, {Type: "path_equals", Value: "/b"}, {Type: "path_equals", Value: "/c"}}}
	r := assembleFunnel(def, "a", "b", funnelRow{total: 10, counts: []uint64{8, 5, 0}, visitors: []uint64{7, 5, 0}, medians: []float64{12345, 999, 0}}, nil)
	s := r.Steps
	if r.Unit != "visits" || r.Total != 10 || s[0].Count != 8 || s[0].FromPrevious != 0.8 || s[0].DropOff != 2 ||
		s[1].FromFirst != 0.625 || s[1].FromPrevious != 0.625 || s[1].DropOff != 3 || s[2].FromPrevious != 0 || s[2].DropOff != 5 || s[0].Visitors != 7 {
		t.Errorf("steps = %+v", s)
	}
	// Medians: step 1→2 reached by 5 tries (12.3 s), step 2→3 by 0 (null), completion by 0 (null), last step none.
	if m := s[0].MedianSecondsToNext; m == nil || *m != 12.3 {
		t.Errorf("median 1→2 = %v", m)
	}
	if s[1].MedianSecondsToNext != nil || s[2].MedianSecondsToNext != nil || r.MedianSecondsToComplete != nil {
		t.Errorf("medians below the minimum = %v %v %v", s[1].MedianSecondsToNext, s[2].MedianSecondsToNext, r.MedianSecondsToComplete)
	}
	empty := assembleFunnel(def, "a", "b", funnelRow{}, nil)
	if empty.Steps[1].FromFirst != 0 || empty.Steps[1].Count != 0 {
		t.Errorf("empty = %+v", empty.Steps)
	}
}

// A funnel of a group: a step without site_id matches on any member, one with site_id only there; a goal must belong
// to the step's member; perSite counts each member's visitors apart.
func TestCompileGroupFunnel(t *testing.T) {
	c := DefaultCatalog()
	members := []uint32{3, 4}
	goals := []sites.Goal{{ID: 7, SiteID: 4, MatchType: sites.MatchPathStartsWith, MatchValue: "/thanks"}}
	def := sites.FunnelDefinition{Mode: sites.FunnelAcrossVisits, WindowSeconds: 86400, Steps: []sites.FunnelStep{
		{Type: sites.MatchPathStartsWith, Value: "/"}, {Type: sites.MatchPathEquals, Value: "/pricing", SiteID: 3}, {Type: sites.StepGoal, Value: "7", SiteID: 4},
	}}
	if err := def.Validate(); err != nil {
		t.Fatal(err)
	}
	cf, err := c.compileFunnel(1, members, true, def, goals, "2026-11-01", "2026-11-30", "", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"if(((site_id = ? AND type = 'pageview' AND startsWith(path, ?)) OR (site_id = ? AND type = 'pageview' AND startsWith(path, ?))), 1, 0)",
		"(site_id, visitor_id) AS vk", "site_id IN (?, ?)",
	} {
		if !strings.Contains(cf.sql, w) {
			t.Errorf("SQL lacks %q in %s", w, cf.sql)
		}
	}
	if cf.args[0] != uint32(3) || cf.args[2] != uint32(4) || cf.args[4] != uint32(3) {
		t.Errorf("args = %v", cf.args[:6])
	}
	for name, d := range map[string]sites.FunnelDefinition{
		"site outside the group": {Steps: []sites.FunnelStep{{Type: sites.MatchPathEquals, Value: "/"}, {Type: sites.MatchPathEquals, Value: "/", SiteID: 5}}},
		"goal of another member": {Steps: []sites.FunnelStep{{Type: sites.MatchPathEquals, Value: "/"}, {Type: sites.StepGoal, Value: "7", SiteID: 3}}},
	} {
		if _, err := c.compileFunnel(1, members, false, d, goals, "2026-11-01", "2026-11-30", "", nil, ""); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
	same := sites.FunnelDefinition{Steps: []sites.FunnelStep{{Type: sites.MatchPathEquals, Value: "/", SiteID: 3}, {Type: sites.MatchPathEquals, Value: "/", SiteID: 4}}}
	if err := same.Validate(); err == nil || !strings.Contains(err.Error(), "across_visits") {
		t.Errorf("steps on two members in same_visit: %v", err)
	}
}

// The comparison period obeys the scope's max_range_days like the main period, before anything runs.
func TestFunnelCompareMaxRange(t *testing.T) {
	conn := &fakeConn{rows: &fakeRows{}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	def := sites.FunnelDefinition{Steps: []sites.FunnelStep{{Type: sites.MatchPathEquals, Value: "/"}, {Type: sites.MatchPathEquals, Value: "/b"}}}
	q := FunnelRun{From: "2026-01-01", To: "2026-01-10", Compare: &FunnelPeriod{From: "2016-01-01", To: "2025-12-31"}}
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}, MaxRangeDays: 30}
	if _, err := e.Funnel(t.Context(), s, def, q); !errors.Is(err, ErrInvalidQuery) || conn.gotSQL != "" {
		t.Fatalf("compare over max_range_days: err = %v (sql %q), want ErrInvalidQuery before anything runs", err, conn.gotSQL)
	}
	q.Compare = &FunnelPeriod{From: "2025-12-22", To: "2025-12-31"}
	if _, err := e.Funnel(t.Context(), s, def, q); err != nil {
		t.Errorf("compare within max_range_days: %v", err)
	}
}
