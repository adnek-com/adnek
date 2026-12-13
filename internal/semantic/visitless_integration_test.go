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
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationVisitlessTraffic: exceptions stored without a visit (session_id 0) count as errors but never as
// traffic: visitors (event mode equal to session mode), users, user_visits, realtime visitors and top channels and
// countries, and journeys' people skip them.
func TestIntegrationVisitlessTraffic(t *testing.T) {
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

	now := time.Date(2026, 12, 10, 12, 30, 30, 0, time.UTC)
	ev := func(site uint32, session, visitor uint64, ago time.Duration, typ, user, channel, country string) event.Event {
		return event.Event{OrgID: 1, SiteID: site, Timestamp: now.Add(-ago), EventID: uuid.New(), SessionID: session, VisitorID: visitor,
			Type: typ, Path: "/", URL: "https://example.com/", Name: "TypeError", UserID: user, Channel: channel, Country: country}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 11, 1, time.Minute, event.TypePageview, "u1", "search", "DE"),
		ev(2, 12, 1, 2*time.Minute, event.TypePageview, "u1", "search", "DE"), // the same person on the second site
		ev(1, 0, 2, 30*time.Second, event.TypeException, "u2", "social", "FR"),
		ev(2, 0, 2, 40*time.Second, event.TypeException, "u2", "social", "FR"),
	}); err != nil {
		t.Fatal(err)
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	run := func(metrics ...string) []any {
		t.Helper()
		res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1},
			From: "2026-12-10", To: "2026-12-10", Metrics: metrics})
		if err != nil {
			t.Fatal(err)
		}
		return res.Rows[0]
	}
	if got, want := run("visitors", "users", "user_visits", "visits", "exceptions"), []any{uint64(1), uint64(1), uint64(1), uint64(1), uint64(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("event mode = %v, want %v (the visitless exception counts as an exception only)", got, want)
	}
	if got := run("visitors", "bounce_rate")[0]; got != uint64(1) {
		t.Errorf("session mode visitors = %v, want 1", got)
	}
	rt, err := eng.Realtime(ctx, 1, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []semantic.RealtimeRow{{Value: "search", Visitors: 1}}; rt.VisitorsNow != 1 || !reflect.DeepEqual(rt.TopChannels, want) ||
		!reflect.DeepEqual(rt.TopCountries, []semantic.RealtimeRow{{Value: "DE", Visitors: 1}}) {
		t.Errorf("realtime = now %d channels %+v countries %+v", rt.VisitorsNow, rt.TopChannels, rt.TopCountries)
	}
	j, err := eng.Journeys(ctx, 1, []uint32{1, 2}, semantic.JourneysQuery{From: "2026-12-10", To: "2026-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	if j.People != 1 || j.MultiSite != 1 {
		t.Errorf("journeys = %d people, %d on two sites, want 1 and 1", j.People, j.MultiSite)
	}
}
