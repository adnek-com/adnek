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
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationExitsVisitGoalsCompare: exits and exit rate per page, visit goals (duration, pages per visit) and
// manual goals with tracked revenue in event and session mode, the visit log's goal marks, and compare_from/compare_to.
func TestIntegrationExitsVisitGoalsCompare(t *testing.T) {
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

	// 2026-01-15, site 1 (seconds from the visit start):
	//   1: / 0, /pricing 60, /signup 180, goal:7 (25) 240   240 s, 3 pages, exit /signup
	//   2: /pricing 0, /pricing 30                          30 s, 2 pages, exit /pricing
	//   3: / 0                                              exit /
	//   4: /pricing 0, goal:7 10, goal:7 (5) 20             20 s, 1 page, exit /pricing
	//   5: /about 0, /pricing 60                            60 s, 2 pages, exit /pricing
	day := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	pv := func(session uint64, sec int, path string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(session)*time.Hour + time.Duration(sec)*time.Second),
			EventID: uuid.New(), SessionID: session, VisitorID: session, Type: event.TypePageview, Path: path,
			URL: "https://example.com" + path, EntryPath: path, Channel: "direct"}
	}
	goal := func(session uint64, sec int, value float64) event.Event {
		e := pv(session, sec, "/")
		e.Type, e.Name, e.Value = event.TypeEvent, "goal:7", value
		return e
	}
	if err := db.WriteEvents(ctx, []event.Event{
		pv(1, 0, "/"), pv(1, 60, "/pricing"), pv(1, 180, "/signup"), goal(1, 240, 25),
		pv(2, 0, "/pricing"), pv(2, 30, "/pricing"),
		pv(3, 0, "/"),
		pv(4, 0, "/pricing"), goal(4, 10, 0), goal(4, 20, 5),
		pv(5, 0, "/about"), pv(5, 60, "/pricing"),
	}); err != nil {
		t.Fatal(err)
	}
	ten := 10.0
	goals := goalList{
		{ID: 5, OrgID: 1, SiteID: 1, Name: "Engaged", MatchType: sites.MatchVisitDuration, MatchValue: "60"},
		{ID: 6, OrgID: 1, SiteID: 1, Name: "Two pages", MatchType: sites.MatchPagesPerVisit, MatchValue: "2"},
		{ID: 7, OrgID: 1, SiteID: 1, Name: "Lead", MatchType: sites.MatchManual, Value: &ten},
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng.UseGoals(&goals, time.Minute)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(q semantic.Query) *semantic.Result {
		t.Helper()
		q.SiteIDs, q.From, q.To = []uint32{1}, "2026-01-15", "2026-01-15"
		res, err := eng.Run(ctx, scope, q)
		if err != nil {
			t.Fatalf("%v: %v", q.Metrics, err)
		}
		return res
	}
	check := func(name string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", name, got, want)
		}
	}

	exits := run(semantic.Query{Metrics: []string{"exits", "visits", "exit_rate"}, Dimensions: []string{"page"},
		Sort: []semantic.Sort{{Field: "page"}}, Totals: true})
	check("exit pages (/about has none)", exits.Rows, [][]any{
		{"/", uint64(1), uint64(2), 50.0}, {"/pricing", uint64(3), uint64(4), 75.0}, {"/signup", uint64(1), uint64(1), 100.0}})
	check("exit totals", exits.Totals, map[string]any{"exits": uint64(5), "visits": uint64(5), "exit_rate": 100.0})
	check("exit rate of /pricing", run(semantic.Query{Metrics: []string{"exit_rate"},
		Filters: []semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}}).Rows, [][]any{{75.0}})
	if _, err := eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: "2026-01-15", To: "2026-01-15",
		Metrics: []string{"exits", "bounce_rate"}}); err == nil {
		t.Error("exits with a visit-level metric: want an error")
	}

	metrics := []string{"goal:5:conversions", "goal:6:conversions", "goal:7:conversions", "goal:7:revenue", "conversions", "conversion_rate"}
	want := [][]any{{uint64(2), uint64(3), uint64(2), 35.0, uint64(4), 80.0}}
	check("visit and manual goals, event mode", run(semantic.Query{Metrics: metrics}).Rows, want)
	got := run(semantic.Query{Metrics: append(metrics, "bounce_rate")}).Rows // session mode
	got[0] = got[0][:len(metrics)]
	check("visit and manual goals, session mode", got, want)
	// The duration goal converts at visit 1's first action 60 s in (/pricing), the pages goal at the 2nd pageview.
	check("goal 5 by page", run(semantic.Query{Metrics: []string{"goal:5:conversions"}, Dimensions: []string{"page"},
		Filters: []semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}}).Rows,
		[][]any{{"/pricing", uint64(2)}})

	// The visits log marks the converting actions.
	vl, err := semantic.NewVisitLog(eng, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := vl.Visits(ctx, 1, 1, semantic.VisitsQuery{From: "2026-01-15", To: "2026-01-15"})
	if err != nil {
		t.Fatal(err)
	}
	converted := map[int]int{}
	for _, v := range list.Visits {
		for _, g := range v.Goals {
			converted[int(g.ID)]++
		}
	}
	check("visits log goals", converted, map[int]int{5: 2, 6: 3, 7: 2})

	// compare_from/compare_to: the same query for another period, aligned by position, with a note on length.
	cmp := run(semantic.Query{Metrics: []string{"visits"}, Interval: "day", CompareFrom: "2026-01-13", CompareTo: "2026-01-14"})
	if cmp.Comparison == nil || cmp.Comparison.From != "2026-01-13" || cmp.Comparison.Note == "" {
		t.Errorf("comparison = %#v", cmp.Comparison)
	} else { // both periods zero-filled by day, so rows align by position
		check("compared rows zero-filled", cmp.Comparison.Rows, [][]any{{"2026-01-13", uint64(0)}, {"2026-01-14", uint64(0)}})
	}
	check("compared rows", cmp.Rows, [][]any{{"2026-01-15", uint64(5)}})
	same := run(semantic.Query{Metrics: []string{"visits"}, Totals: true, CompareFrom: "2026-01-15", CompareTo: "2026-01-15"})
	check("same-length comparison", *same.Comparison, semantic.Comparison{From: "2026-01-15", To: "2026-01-15",
		Rows: [][]any{{uint64(5)}}, Totals: map[string]any{"visits": uint64(5)}})
	if _, err := eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: "2026-01-15", To: "2026-01-15",
		Metrics: []string{"visits"}, CompareFrom: "2026-01-14"}); err == nil {
		t.Error("compare_from without compare_to: want an error")
	}
}
