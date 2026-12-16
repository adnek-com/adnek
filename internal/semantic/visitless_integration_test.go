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

// TestIntegrationVisitlessPassive: views and interactions that joined no visit (ingest stores them with session_id 0)
// count in their own reports (forms, media, content impressions) but make no visit: no visit row (visits_mv, 00035), no
// entry in the visits log, no visit or visitor in event or session mode, no bounce.
func TestIntegrationVisitlessPassive(t *testing.T) {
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

	day := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ev := func(session, visitor uint64, min int, typ, name string, props map[string]string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(min) * time.Minute), EventID: uuid.New(),
			SessionID: session, VisitorID: visitor, Type: typ, Name: name, Path: "/", URL: "https://example.com/", Props: props}
	}
	form := map[string]string{event.PropAction: "view"}
	media := func(mid string) map[string]string {
		return map[string]string{event.PropAction: "impression", event.PropMediaID: mid}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		ev(11, 1, 0, event.TypePageview, "", nil),
		ev(11, 1, 1, event.TypeForm, "signup", form),
		ev(11, 1, 2, event.TypeMedia, "https://example.com/a.mp4", media("m1")),
		ev(0, 2, 40, event.TypeForm, "signup", form), // a tab left open past the timeout
		ev(0, 2, 41, event.TypeMedia, "https://example.com/a.mp4", media("m2")),
		ev(0, 2, 42, event.TypeContentImpression, "", map[string]string{"content_name": "banner"}),
		ev(0, 2, 43, event.TypeProductView, "", nil),
	}); err != nil {
		t.Fatal(err)
	}
	var rows uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM visits FINAL WHERE org_id = 1").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("visit rows = %d (%v), want 1: visitless events make none", rows, err)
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
	if got, want := run("visits", "visitors", "content_impressions"), []any{uint64(1), uint64(1), uint64(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("event mode = %v, want %v", got, want)
	}
	if got, want := run("visits", "visitors", "bounce_rate"), []any{uint64(1), uint64(1), 100.0}; !reflect.DeepEqual(got, want) {
		t.Errorf("session mode = %v, want %v", got, want)
	}
	vl, err := semantic.NewVisitLog(eng, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := vl.Visits(ctx, 1, 1, semantic.VisitsQuery{From: "2026-12-10", To: "2026-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Visits) != 1 {
		t.Errorf("visits log: %d visits, want 1", len(list.Visits))
	}
	forms, err := eng.Forms(ctx, 1, 1, semantic.FormsQuery{From: "2026-12-10", To: "2026-12-10", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(forms.Forms) != 1 || forms.Forms[0].Views != 2 {
		t.Errorf("forms = %+v, want signup with 2 views", forms.Forms)
	}
	mr, err := eng.Media(ctx, 1, 1, semantic.MediaQuery{From: "2026-12-10", To: "2026-12-10", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(mr.Media) != 1 || mr.Media[0].Impressions != 2 {
		t.Errorf("media = %+v, want a.mp4 with 2 impressions", mr.Media)
	}
}
