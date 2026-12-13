package semantic

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

// Hostile text that must only ever reach ClickHouse as a bound value.
const evil = "x'] OR 1=1 --"

func TestGoalConditionProps(t *testing.T) {
	g := sites.Goal{ID: 5, SiteID: 3, MatchType: sites.MatchEventName, MatchValue: "subscription_started", Conditions: []sites.PropCondition{
		{Key: "plan", Op: "eq", Value: "pro"},
		{Key: "src", Op: "neq", Value: evil},
		{Key: "ref", Op: "contains", Value: "news"},
		{Key: "path", Op: "starts_with", Value: "/a"},
	}}
	sql, args := goalCondition(g, "", nil)
	want := "(site_id = ? AND type = 'event' AND name = ? AND props[?] = ? AND props[?] != ? AND position(props[?], ?) > 0 AND startsWith(props[?], ?))"
	if sql != want {
		t.Fatalf("sql = %s\nwant  %s", sql, want)
	}
	wantArgs := []any{uint32(3), "subscription_started", "plan", "pro", "src", evil, "ref", "news", "path", "/a"}
	if !slices.Equal(args, wantArgs) {
		t.Fatalf("args = %v, want %v", args, wantArgs)
	}
	if strings.Count(sql, "?") != len(args) {
		t.Fatalf("%d placeholders for %d args", strings.Count(sql, "?"), len(args))
	}
}

// Keys and values are bound even when they were never validated (defence in depth), and an unknown op matches nothing.
func TestGoalConditionInjection(t *testing.T) {
	g := sites.Goal{SiteID: 1, MatchType: sites.MatchEventName, MatchValue: evil, Conditions: []sites.PropCondition{
		{Key: evil, Op: "eq", Value: evil},
		{Key: "k", Op: "1=1) OR (1", Value: "v"},
	}}
	sql, args := goalCondition(g, "", nil)
	if strings.Contains(sql, "'] OR") || strings.Contains(sql, "1=1") {
		t.Fatalf("hostile text reached the SQL: %s", sql)
	}
	if !strings.HasSuffix(sql, " AND 0)") {
		t.Fatalf("unknown op must match nothing: %s", sql)
	}
	if strings.Count(sql, "?") != len(args) || !slices.Contains(args, any(evil)) {
		t.Fatalf("sql %s args %v", sql, args)
	}
}

func TestGoalPathMatches(t *testing.T) {
	g := sites.Goal{SiteID: 1, MatchType: sites.MatchPathMatches, MatchValue: "/sale/50%_off/*"}
	sql, args := goalCondition(g, "", nil)
	if sql != "(site_id = ? AND type = 'pageview' AND path LIKE ?)" {
		t.Fatalf("sql = %s", sql)
	}
	if args[1] != `/sale/50\%\_off/%` {
		t.Fatalf("pattern = %v", args[1])
	}
}

func TestFunnelStepConditions(t *testing.T) {
	s := sites.FunnelStep{Type: sites.MatchEventName, Value: "workout_completed", Conditions: []sites.PropCondition{{Key: "type", Op: "eq", Value: "hiit"}}}
	sql, args, err := stepCondition([]uint32{2}, 0, s, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "name = ? AND props[?] = ?") || !slices.Equal(args, []any{uint32(2), "workout_completed", "type", "hiit"}) {
		t.Fatalf("sql %s args %v", sql, args)
	}
}

func TestEventValueGoalRevenue(t *testing.T) {
	v := 5.0
	goals := []sites.Goal{{ID: 9, SiteID: 1, MatchType: sites.MatchEventName, MatchValue: "buy", Value: &v, ValueMode: sites.ValueEvent}}
	sql, _, err := DefaultCatalog().Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
		Dimensions: []string{"host"}, Metrics: []string{"goal:9:revenue"}}, goals...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "maxMapIf([session_id], [if(value > 0, value, 5)]") {
		t.Fatalf("event-value revenue not read from value: %s", sql)
	}
}

func TestPropMetrics(t *testing.T) {
	cat := DefaultCatalog()
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"sum:props.duration_min", "avg:props.duration_min"}}
	sql, args, err := cat.Compile(1, q)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ifNull(round(sum(if(isFinite(toFloat64OrNull(props['duration_min']))", "ifNull(round(avg("} {
		if !strings.Contains(sql, want) {
			t.Fatalf("missing %q in %s", want, sql)
		}
	}
	if strings.Count(sql, "?") != len(args) {
		t.Fatalf("%d placeholders for %d args", strings.Count(sql, "?"), len(args))
	}
	for _, bad := range []string{"sum:props." + evil, "sum:props.", "avg:props.a'b", "max:props.x"} {
		q.Metrics = []string{bad}
		if _, _, err := cat.Compile(1, q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%q: err = %v, want invalid", bad, err)
		}
	}
	// Per action: never in session mode.
	q.Metrics = []string{"sum:props.duration_min", "bounce_rate"}
	if _, _, err := cat.Compile(1, q); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("prop metric with bounce_rate: err = %v, want invalid", err)
	}
	if !cat.KnownMetric("sum:props.x") || !cat.KnownMetric("goal:3:revenue") || !cat.KnownMetric("visits") || cat.KnownMetric("calc:1") || cat.KnownMetric("nope") {
		t.Error("KnownMetric")
	}
}

func TestCalculatedMetrics(t *testing.T) {
	cat := DefaultCatalog()
	calcs := []sites.CalculatedMetric{
		{ID: 1, Name: "Pages per visitor", Op: sites.CalcRatio, MetricA: "pageviews", MetricB: "visitors", Format: sites.CalcNumber},
		{ID: 2, Name: "Bounce gap", Op: sites.CalcDifference, MetricA: "bounce_rate", MetricB: "conversion_rate", Format: sites.CalcPercent},
		{ID: 3, Name: "Signup rate", Op: sites.CalcRatio, MetricA: "goal:4:conversions", MetricB: "visits", Format: sites.CalcPercent},
		{ID: 4, Name: "Broken", Op: sites.CalcRatio, MetricA: "nope", MetricB: "visits", Format: sites.CalcNumber},
	}
	goals := []sites.Goal{{ID: 4, SiteID: 1, MatchType: sites.MatchEventName, MatchValue: evil}}
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Dimensions: []string{"page"}}
	run := func(ids ...string) (string, []any, error) {
		q.Metrics = ids
		cq, err := cat.compile(1, q, goals, calcs)
		if err != nil {
			return "", nil, err
		}
		return cq.sql, cq.args, nil
	}
	sql, _, err := run("calc:1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "ifNull(round(toFloat64(countIf(type = 'pageview')) / nullIf(toFloat64(uniqIf(visitor_id, type = 'pageview')), 0), 2), nan) AS m0") {
		t.Fatalf("ratio: %s", sql)
	}
	// A goal operand keeps its bound args in SQL order.
	sql, args, err := run("calc:3")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sql, "round(100 * toFloat64(uniqIf(session_id, (site_id = ? AND type = 'event' AND name = ?)))") ||
		strings.Count(sql, "?") != len(args) || args[1] != evil || strings.Contains(sql, "1=1") {
		t.Fatalf("goal operand: %s %v", sql, args)
	}
	// A visit-level operand switches the query to session mode, where page cannot be grouped.
	if _, _, err := run("calc:2"); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("calc:2 by page: err = %v, want invalid (visit-level operand)", err)
	}
	q.Dimensions = []string{"channel"}
	if sql, _, err = run("calc:2"); err != nil || !strings.Contains(sql, "round(toFloat64(round(100 * countIf(s_actions = 1) / count(), 1)) - toFloat64(") {
		t.Fatalf("difference: %v %s", err, sql)
	}
	for _, id := range []string{"calc:4", "calc:99", "calc:x"} {
		if _, _, err := run(id); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want invalid", id, err)
		}
	}
	if got := withOperands([]string{"visits", "calc:1"}, calcs); !slices.Equal(got, []string{"visits", "calc:1", "pageviews", "visitors"}) {
		t.Errorf("withOperands = %v", got)
	}
	m := CalculatedMetrics(calcs[:1])[0]
	if m.ID != "calc:1" || m.Unit != UnitRatio || m.Name != "Pages per visitor" {
		t.Errorf("catalog entry = %+v", m)
	}
}

type calcList []sites.CalculatedMetric

func (l calcList) ListCalculatedMetrics(context.Context, uint32) ([]sites.CalculatedMetric, error) {
	return l, nil
}

func TestCalcsFor(t *testing.T) {
	e := &Engine{}
	if got, _ := e.calcsFor(context.Background(), 1, Query{Metrics: []string{"calc:1"}}); got != nil {
		t.Fatal("without a source no calculated metrics")
	}
	e.UseCalculatedMetrics(calcList{{ID: 1}}, 0)
	got, err := e.calcsFor(context.Background(), 1, Query{Metrics: []string{"calc:1"}})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v %v", got, err)
	}
	if got, _ := e.calcsFor(context.Background(), 1, Query{Metrics: []string{"visits"}}); got != nil {
		t.Fatal("loaded without a calc metric")
	}
}
