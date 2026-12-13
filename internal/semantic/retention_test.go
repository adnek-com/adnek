package semantic

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestRetentionNormalize(t *testing.T) {
	q := RetentionQuery{From: "2026-11-04", To: "2026-11-20"}
	if err := q.normalize(); err != nil {
		t.Fatal(err)
	}
	if q.Granularity != RetentionWeek || q.Periods != 8 || q.By != RetentionByVisitor || q.Entry.Type != RetentionFirstVisit || q.Return.Type != RetentionAnyVisit {
		t.Errorf("defaults = %+v", q)
	}
	for _, bad := range []RetentionQuery{
		{Granularity: "year"},
		{Granularity: RetentionDay, Periods: 32},
		{By: "device"},
		{Entry: RetentionCondition{Type: RetentionAnyVisit}},
		{Return: RetentionCondition{Type: RetentionFirstVisit}},
		{Entry: RetentionCondition{Type: RetentionGoal, Value: "x"}},
		{Return: RetentionCondition{Type: RetentionEvent}},
	} {
		if err := bad.normalize(); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
}

func TestRetentionBounds(t *testing.T) {
	q := RetentionQuery{From: "2026-11-04", To: "2026-11-20", Timezone: "Europe/Berlin", Entry: RetentionCondition{Type: RetentionEvent, Value: "workout"}}
	if err := q.normalize(); err != nil {
		t.Fatal(err)
	}
	w, err := retentionBounds(q)
	if err != nil {
		t.Fatal(err)
	}
	// Weeks: Wed 4 Nov widens to Mon 2 Nov, Fri 20 Nov to Sun 22 Nov; returns are read 8 weeks further.
	if got := w.fromC.Format(dateLayout) + " " + w.toC.Format(dateLayout); got != "2026-11-02 2026-11-23" {
		t.Errorf("civil = %s", got)
	}
	if want := time.Date(2026, 11, 1, 23, 0, 0, 0, time.UTC); !w.start.Equal(want) || !w.lo.Equal(want) {
		t.Errorf("start = %v lo = %v", w.start, w.lo)
	}
	if want := time.Date(2027, 1, 17, 23, 0, 0, 0, time.UTC); !w.hi.Equal(want) {
		t.Errorf("hi = %v", w.hi)
	}
	q.Entry = RetentionCondition{Type: RetentionFirstVisit}
	if w, _ = retentionBounds(q); !w.lo.Equal(w.start.Add(-historyLookback)) {
		t.Errorf("first visit lo = %v", w.lo)
	}
	q.Granularity, q.From, q.To = RetentionDay, "2026-01-01", "2026-06-01"
	if _, err := retentionBounds(q); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("long daily range: err = %v", err)
	}
}

func TestCompileRetention(t *testing.T) {
	c := DefaultCatalog()
	goals := []sites.Goal{{ID: 7, SiteID: 3, MatchType: sites.MatchPathStartsWith, MatchValue: "/pricing"}}
	for _, tc := range []struct {
		name string
		q    RetentionQuery
		want []string
	}{
		{"defaults", RetentionQuery{}, []string{"visitor_id AS pk", "consent > 0", "minIf(ts, 1)", "toMonday(ts, 'Europe/Berlin')", "range(1, 9)", "intDiv(dateDiff('day', c, d), 7)"}},
		{"users per site, goal and event, monthly", RetentionQuery{By: RetentionByUser, PerSite: true, Granularity: RetentionMonth,
			Entry: RetentionCondition{Type: RetentionGoal, Value: "7"}, Return: RetentionCondition{Type: RetentionEvent, Value: "workout"},
			Filters: []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}, {Dimension: "page", Op: "neq", Values: []string{"/x"}}}},
			[]string{"(site_id, user_id) AS pk", "user_id != ''", "startsWith(path, ?)", "name = ?", "dateDiff('month', c, d)", "session_id NOT IN (SELECT session_id"}},
	} {
		q := tc.q
		q.From, q.To, q.Timezone = "2026-09-01", "2026-11-30", "Europe/Berlin"
		if err := q.normalize(); err != nil {
			t.Fatal(err)
		}
		w, err := retentionBounds(q)
		if err != nil {
			t.Fatal(err)
		}
		sql, args, err := c.compileRetention(1, []uint32{3}, q, w, goals)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := strings.Count(sql, "?"); got != len(args) {
			t.Errorf("%s: %d placeholders, %d args", tc.name, got, len(args))
		}
		for _, s := range append(tc.want, "org_id = ?", "HAVING first >= ? AND first < ?", "sumForEach(") {
			if !strings.Contains(sql, s) {
				t.Errorf("%s: SQL lacks %q:\n%s", tc.name, s, sql)
			}
		}
	}
	q := RetentionQuery{From: "2026-11-01", To: "2026-11-30", Entry: RetentionCondition{Type: RetentionGoal, Value: "8"}}
	_ = q.normalize()
	w, _ := retentionBounds(q)
	if _, _, err := c.compileRetention(1, []uint32{3}, q, w, goals); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("unknown goal: err = %v", err)
	}
}

func TestAssembleRetention(t *testing.T) {
	q := RetentionQuery{From: "2026-11-02", To: "2026-11-15", Granularity: RetentionWeek, Periods: 3}
	_ = q.normalize()
	w, _ := retentionBounds(q)
	day := func(s string) time.Time { d, _ := time.Parse(dateLayout, s); return d }
	rows := []retentionRow{
		{cohort: day("2026-11-02"), size: 10, ret: []uint64{5, 4, 1}},
		{cohort: day("2026-11-09"), size: 4, ret: []uint64{2, 1, 0}},
	}
	// Today is Wed 25 Nov: week 3 of the first cohort (23 Nov) and week 2 of the second are running; week 3 of the
	// second (30 Nov) has not started.
	res := assembleRetention(q, w, rows, day("2026-11-25"))
	if res.People != 14 || res.From != "2026-11-02" || res.To != "2026-11-15" || len(res.Cohorts) != 2 {
		t.Fatalf("res = %+v", res)
	}
	a, b := res.Cohorts[0], res.Cohorts[1]
	if len(a.Cells) != 3 || a.Cells[0].Rate != 0.5 || a.Cells[1].Running || !a.Cells[2].Running {
		t.Errorf("first cohort = %+v", a.Cells)
	}
	if len(b.Cells) != 2 || b.Cells[0].Returned != 2 || !b.Cells[1].Running {
		t.Errorf("second cohort = %+v", b.Cells)
	}
	// Average over ended periods: week 1 (5+2)/(10+4), week 2 only the first cohort, week 3 none.
	if len(res.Average) != 2 || res.Average[0].Rate != 0.5 || res.Average[1].Returned != 4 || res.Average[1].Rate != 0.4 {
		t.Errorf("average = %+v", res.Average)
	}
}

// TestRetentionScope: sites outside the scope and visitor-level filters without visits:read fail before any query.
func TestRetentionScope(t *testing.T) {
	e := &Engine{cat: DefaultCatalog()}
	q := RetentionQuery{From: "2026-11-01", To: "2026-11-30", Filters: []Filter{{Dimension: "user_id", Op: "eq", Values: []string{"x"}}}}
	if _, err := e.Retention(t.Context(), Scope{OrgID: 1, SiteIDs: []uint32{3}}, q); !errors.Is(err, ErrVisitorLevel) {
		t.Errorf("visitor-level filter: err = %v", err)
	}
	if _, err := e.Retention(t.Context(), Scope{OrgID: 1}, RetentionQuery{From: "2026-11-01", To: "2026-11-30"}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("no sites: err = %v", err)
	}
}
