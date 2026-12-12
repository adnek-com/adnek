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

type goalList []sites.Goal

func (g *goalList) ListGoalsByOrg(context.Context, uint32) ([]sites.Goal, error) { return *g, nil }

// TestIntegrationGoals: goals are defined only after the events were stored and still count them
// (retroactive), with the same results in event mode and session mode.
func TestIntegrationGoals(t *testing.T) {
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

	// 2026-01-15, site 1:
	//   1 search: / → /signup → event signup     goals 1 and 2
	//   2 direct: /docs/a → /docs/b             goal 3
	//   3 direct: /                              none
	//   4 search: event signup on /pricing       goal 2
	// site 2 (same org): visit 5 with event signup, matching no goal of site 1.
	day := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	ev := func(site uint32, session uint64, at time.Duration, typ, path, name, channel string) event.Event {
		return event.Event{OrgID: 1, SiteID: site, Timestamp: day.Add(at), EventID: uuid.New(), SessionID: session, VisitorID: session,
			Type: typ, Path: path, URL: "https://example.com" + path, Name: name, EntryPath: path, Channel: channel}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 1, 0, event.TypePageview, "/", "", "search"),
		ev(1, 1, time.Minute, event.TypePageview, "/signup", "", "search"),
		ev(1, 1, 2*time.Minute, event.TypeEvent, "/signup", "signup", "search"),
		ev(1, 2, time.Hour, event.TypePageview, "/docs/a", "", "direct"),
		ev(1, 2, time.Hour+time.Minute, event.TypePageview, "/docs/b", "", "direct"),
		ev(1, 3, 2*time.Hour, event.TypePageview, "/", "", "direct"),
		ev(1, 4, 3*time.Hour, event.TypeEvent, "/pricing", "signup", "search"),
		ev(2, 5, 3*time.Hour, event.TypeEvent, "/", "signup", "direct"),
	}); err != nil {
		t.Fatal(err)
	}

	// The goals only exist now, after the events.
	ten := 10.0
	goals := goalList{
		{ID: 1, OrgID: 1, SiteID: 1, Name: "Signup page", MatchType: sites.MatchPathEquals, MatchValue: "/signup"},
		{ID: 2, OrgID: 1, SiteID: 1, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "signup", Value: &ten},
		{ID: 3, OrgID: 1, SiteID: 1, Name: "Docs", MatchType: sites.MatchPathStartsWith, MatchValue: "/docs"},
		{ID: 4, OrgID: 1, SiteID: 1, Name: "Old", MatchType: sites.MatchPathContains, MatchValue: "/", Archived: true},
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng.UseGoals(&goals, time.Minute)

	run := func(q semantic.Query) [][]any {
		t.Helper()
		q.SiteIDs, q.From, q.To = []uint32{1}, "2026-01-15", "2026-01-15"
		res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: q.SiteIDs}, q)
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

	check("totals", run(semantic.Query{Metrics: []string{"conversions", "conversion_rate", "visits"}}),
		[][]any{{uint64(3), 75.0, uint64(4)}}) // 1, 2, 4; the archived goal 4 would match 3 too
	check("per goal", run(semantic.Query{Metrics: []string{"goal:1:conversions", "goal:2:conversions", "goal:2:revenue", "goal:2:conversion_rate", "goal:3:conversions", "goal:4:conversions"}}),
		[][]any{{uint64(1), uint64(2), 20.0, 50.0, uint64(1), uint64(3)}})

	byChannel := semantic.Query{Metrics: []string{"conversions", "conversion_rate", "goal:2:revenue"}, Dimensions: []string{"channel"}, Sort: []semantic.Sort{{Field: "channel"}}}
	want := [][]any{{"direct", uint64(1), 50.0, 0.0}, {"search", uint64(2), 100.0, 20.0}}
	check("event mode by channel", run(byChannel), want)
	byChannel.Metrics = append(byChannel.Metrics, "bounce_rate") // switches to session mode
	got := run(byChannel)
	for i := range got {
		got[i] = got[i][:4]
	}
	check("session mode by channel", got, want)

	// Session mode with a positive event-level filter counts only goal actions that match it (as event mode).
	filtered := semantic.Query{Metrics: []string{"goal:2:conversions"}, Filters: []semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/signup"}}}}
	check("event mode filtered", run(filtered), [][]any{{uint64(1)}})
	filtered.Metrics = append(filtered.Metrics, "avg_visit_duration")
	check("session mode filtered", run(filtered), [][]any{{uint64(1), 120.0}})

	// Editing a goal changes history at once (after the cache is dropped).
	goals[2].MatchValue = "/docs/b"
	eng.ForgetGoals(1)
	check("edited goal", run(semantic.Query{Metrics: []string{"goal:3:conversions"}}), [][]any{{uint64(1)}})
	goals[2].MatchValue = "/doc"
	goals[2].MatchType = sites.MatchPathEquals
	eng.ForgetGoals(1)
	check("edited goal, no match", run(semantic.Query{Metrics: []string{"goal:3:conversions", "conversions"}}), [][]any{{uint64(0), uint64(2)}})
}
