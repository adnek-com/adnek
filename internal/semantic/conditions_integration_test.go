//go:build integration

package semantic_test

import (
	"context"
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

type calcSource []sites.CalculatedMetric

func (c calcSource) ListCalculatedMetrics(context.Context, uint32) ([]sites.CalculatedMetric, error) {
	return c, nil
}

// TestIntegrationGoalConditions: property conditions, path patterns, event-value revenue, numeric prop metrics,
// calculated metrics and prop key discovery, all defined after the events were stored (retroactive).
func TestIntegrationGoalConditions(t *testing.T) {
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

	// Recent, so prop discovery (last 30 days) sees them; midnight UTC, so the 5 hours of events stay on one day.
	day := time.Now().UTC().Add(-48 * time.Hour).Truncate(24 * time.Hour)
	from := day.Format("2006-01-02")
	ev := func(session uint64, at time.Duration, typ, path, name string, value float64, props map[string]string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(at), EventID: uuid.New(), SessionID: session, VisitorID: session,
			Type: typ, Path: path, URL: "https://example.com" + path, Name: name, EntryPath: path, Channel: "direct", Value: value, Props: props}
	}
	// Visits: 1 subscribes pro (value 49) after /blog/a/comments, 2 subscribes free (no value), 3 subscribes pro twice
	// (values 10 and 30), 4 reads /sale/50%_off. Workouts carry a numeric duration (one invalid value).
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 0, event.TypePageview, "/blog/a/comments", "", 0, nil),
		ev(1, time.Minute, event.TypeEvent, "/", "subscription_started", 49, map[string]string{"plan": "pro", "src": "ad"}),
		ev(2, time.Hour, event.TypeEvent, "/", "subscription_started", 0, map[string]string{"plan": "free"}),
		ev(3, 2*time.Hour, event.TypeEvent, "/", "subscription_started", 10, map[string]string{"plan": "pro-annual"}),
		ev(3, 2*time.Hour+time.Minute, event.TypeEvent, "/", "subscription_started", 30, map[string]string{"plan": "pro"}),
		ev(4, 3*time.Hour, event.TypePageview, "/sale/50%_off", "", 0, nil),
		ev(4, 3*time.Hour+time.Minute, event.TypePageview, "/sale/50abcoff", "", 0, nil),
		ev(5, 4*time.Hour, event.TypeEvent, "/", "workout_completed", 0, map[string]string{"duration_min": "30", "type": "hiit"}),
		ev(5, 4*time.Hour+time.Minute, event.TypeEvent, "/", "workout_completed", 0, map[string]string{"duration_min": "15.5", "type": "yoga"}),
		ev(6, 5*time.Hour, event.TypeEvent, "/", "workout_completed", 0, map[string]string{"duration_min": "n/a", "type": "hiit"}),
	}); err != nil {
		t.Fatal(err)
	}

	five := 5.0
	goals := goalList{
		{ID: 1, OrgID: 1, SiteID: 1, Name: "Pro", MatchType: sites.MatchEventName, MatchValue: "subscription_started",
			Conditions: []sites.PropCondition{{Key: "plan", Op: "eq", Value: "pro"}}, Value: &five, ValueMode: sites.ValueEvent},
		{ID: 2, OrgID: 1, SiteID: 1, Name: "Any pro", MatchType: sites.MatchEventName, MatchValue: "subscription_started",
			Conditions: []sites.PropCondition{{Key: "plan", Op: "starts_with", Value: "pro"}}, Value: &five},
		{ID: 3, OrgID: 1, SiteID: 1, Name: "Not free", MatchType: sites.MatchEventName, MatchValue: "subscription_started",
			Conditions: []sites.PropCondition{{Key: "plan", Op: "neq", Value: "free"}, {Key: "src", Op: "contains", Value: "a"}}},
		{ID: 4, OrgID: 1, SiteID: 1, Name: "Comments", MatchType: sites.MatchPathMatches, MatchValue: "/blog/*/comments"},
		{ID: 5, OrgID: 1, SiteID: 1, Name: "Sale", MatchType: sites.MatchPathMatches, MatchValue: "/sale/50%_off"},
		{ID: 6, OrgID: 1, SiteID: 1, Name: "Hostile", MatchType: sites.MatchEventName, MatchValue: "subscription_started",
			Conditions: []sites.PropCondition{{Key: "plan", Op: "eq", Value: "x' OR 1=1 --"}}},
	}
	calcs := calcSource{
		{ID: 1, Name: "Pro share", Op: sites.CalcRatio, MetricA: "goal:1:conversions", MetricB: "events", Format: sites.CalcPercent},
		{ID: 2, Name: "Events minus visits", Op: sites.CalcDifference, MetricA: "events", MetricB: "visits", Format: sites.CalcNumber},
		{ID: 3, Name: "Per nothing", Op: sites.CalcRatio, MetricA: "visits", MetricB: "orders", Format: sites.CalcNumber},
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng.UseGoals(&goals, time.Minute)
	eng.UseCalculatedMetrics(calcs, time.Minute)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(q semantic.Query) [][]any {
		t.Helper()
		q.SiteIDs, q.From, q.To = []uint32{1}, from, from
		res, err := eng.Run(ctx, scope, q)
		if err != nil {
			t.Fatalf("%v: %v", q.Metrics, err)
		}
		return res.Rows
	}
	check := func(name string, got, want [][]any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: rows = %#v, want %#v", name, got, want)
		}
	}

	check("conditions", run(semantic.Query{Metrics: []string{"goal:1:conversions", "goal:2:conversions", "goal:3:conversions", "goal:6:conversions"}}),
		[][]any{{uint64(2), uint64(2), uint64(1), uint64(0)}})
	check("patterns", run(semantic.Query{Metrics: []string{"goal:4:conversions", "goal:5:conversions"}}),
		[][]any{{uint64(1), uint64(1)}})
	// Event value: visit 1 sent 49, visit 3 the highest of 10 (pro-annual, no match) and 30 → 79. Fixed: 2 × 5.
	check("event-value revenue", run(semantic.Query{Metrics: []string{"goal:1:revenue", "goal:2:revenue"}}),
		[][]any{{79.0, 10.0}})
	check("event-value revenue, session mode", [][]any{run(semantic.Query{Metrics: []string{"goal:1:revenue", "bounce_rate"}})[0][:1]},
		[][]any{{79.0}})
	check("numeric props", run(semantic.Query{Metrics: []string{"sum:props.duration_min", "avg:props.duration_min", "avg:props.missing"}}),
		[][]any{{45.5, 22.75, nil}})
	check("numeric props by type", run(semantic.Query{Metrics: []string{"sum:props.duration_min"}, Dimensions: []string{"props.type"},
		Filters: []semantic.Filter{{Dimension: "event_name", Op: "eq", Values: []string{"workout_completed"}}}, Sort: []semantic.Sort{{Field: "props.type"}}}),
		[][]any{{"hiit", 30.0}, {"yoga", 15.5}})
	// 2 pro conversions of 7 events; 7 events - 6 visits; a zero denominator reads null.
	check("calculated metrics", run(semantic.Query{Metrics: []string{"calc:1", "calc:2", "calc:3"}}),
		[][]any{{28.6, 1.0, nil}})

	keys, err := eng.PropKeys(ctx, scope, 1, "subscription_started")
	if err != nil {
		t.Fatal(err)
	}
	if want := []semantic.PropKey{{Key: "plan", Events: 4}, {Key: "src", Events: 1}}; !reflect.DeepEqual(keys, want) {
		t.Errorf("prop keys = %+v, want %+v", keys, want)
	}
	all, err := eng.PropKeys(ctx, scope, 1, "")
	if err != nil || len(all) != 4 || all[0].Key != "plan" {
		t.Errorf("all prop keys = %+v (%v)", all, err)
	}
	if _, err := eng.PropKeys(ctx, scope, 2, ""); err == nil {
		t.Error("prop keys of a site outside the scope")
	}
}
