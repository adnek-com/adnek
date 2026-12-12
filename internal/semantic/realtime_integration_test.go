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

func TestIntegrationRealtime(t *testing.T) {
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
	ev := func(org, site uint32, session, visitor uint64, ago time.Duration, typ, path, name, channel string) event.Event {
		return event.Event{OrgID: org, SiteID: site, Timestamp: now.Add(-ago), EventID: uuid.New(), SessionID: session, VisitorID: visitor,
			Type: typ, Path: path, URL: "https://example.com" + path, Title: "T " + path, Name: name, Channel: channel,
			Country: "DE", DeviceType: "desktop", UserID: "u-secret"}
	}
	events := []event.Event{
		ev(1, 1, 1, 1, time.Minute, event.TypePageview, "/", "", "search"),
		ev(1, 1, 1, 1, 30*time.Second, event.TypeEvent, "/", "signup", "search"),
		ev(1, 1, 2, 2, 2*time.Minute, event.TypePageview, "/pricing", "", ""),
		ev(1, 1, 3, 3, 10*time.Minute, event.TypePageview, "/", "", "social"), // in the chart and feed, not "now"
		ev(1, 1, 4, 4, 40*time.Minute, event.TypePageview, "/old", "", ""),    // outside every window
		ev(2, 1, 9, 9, time.Minute, event.TypePageview, "/foreign-org", "", ""),
		ev(1, 2, 8, 8, time.Minute, event.TypePageview, "/other-site", "", ""),
	}
	events[2].Country = "" // unknown
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteEvents(ctx, events[:1]); err != nil { // queue redelivery, deduplicated by FINAL
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	got, err := eng.Realtime(ctx, 1, 1, now)
	if err != nil {
		t.Fatal(err)
	}
	last := now.Add(-30 * time.Second)
	if got.VisitorsNow != 2 || got.VisitsNow != 2 || got.LastEventAt == nil || !got.LastEventAt.Equal(last) || !got.GeneratedAt.Equal(now) {
		t.Errorf("summary = now %d/%d last %v generated %v", got.VisitorsNow, got.VisitsNow, got.LastEventAt, got.GeneratedAt)
	}
	if len(got.Minutes) != semantic.RealtimeMinutes || !got.Minutes[29].Minute.Equal(time.Date(2026, 12, 10, 12, 30, 0, 0, time.UTC)) {
		t.Fatalf("minutes = %+v", got.Minutes)
	}
	perMinute := map[int]uint64{}
	for i, m := range got.Minutes {
		if m.Pageviews > 0 {
			perMinute[i] = m.Pageviews
		}
	}
	// 12:29:30 → minute 12:29 (index 28), 12:28:30 → 12:28 (27), 12:20:30 → 12:20 (19).
	if want := map[int]uint64{28: 1, 27: 1, 19: 1}; !reflect.DeepEqual(perMinute, want) {
		t.Errorf("pageviews per minute = %v, want %v", perMinute, want)
	}
	if want := []semantic.RealtimeRow{{Value: "/", Visitors: 1}, {Value: "/pricing", Visitors: 1}}; !reflect.DeepEqual(got.TopPages, want) {
		t.Errorf("top pages = %+v", got.TopPages)
	}
	if want := []semantic.RealtimeRow{{Value: "", Visitors: 1}, {Value: "search", Visitors: 1}}; !reflect.DeepEqual(got.TopChannels, want) {
		t.Errorf("top channels = %+v", got.TopChannels)
	}
	if want := []semantic.RealtimeRow{{Value: "", Visitors: 1}, {Value: "DE", Visitors: 1}}; !reflect.DeepEqual(got.TopCountries, want) {
		t.Errorf("top countries = %+v", got.TopCountries)
	}
	var feed []string
	for _, a := range got.Feed {
		feed = append(feed, a.Type+" "+a.Path+" "+a.EventName+" "+a.Channel)
	}
	if want := []string{"event / signup search", "pageview /  search", "pageview /pricing  ", "pageview /  social"}; !reflect.DeepEqual(feed, want) {
		t.Errorf("feed = %q, want %q", feed, want)
	}
	if a := got.Feed[0]; !a.TS.Equal(last) || a.Country != "DE" || a.DeviceType != "desktop" || a.Title != "T /" {
		t.Errorf("feed[0] = %+v", a)
	}

	// A quiet site: zero-filled minutes, empty lists, no last event.
	quiet, err := eng.Realtime(ctx, 1, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	if quiet.VisitorsNow != 0 || quiet.LastEventAt != nil || len(quiet.Minutes) != semantic.RealtimeMinutes ||
		quiet.TopPages == nil || len(quiet.TopPages) != 0 || quiet.TopCountries == nil || quiet.Feed == nil || len(quiet.Feed) != 0 {
		t.Errorf("quiet = %+v", quiet)
	}
}
