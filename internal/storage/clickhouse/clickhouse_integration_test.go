//go:build integration

package clickhouse

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegration(t *testing.T) {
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

	for range 2 { // idempotent
		if err := Migrate(ctx, url); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC().Truncate(time.Millisecond)
	dup := uuid.New()
	events := []event.Event{
		{OrgID: 1, SiteID: 1, Timestamp: now, EventID: dup, SessionID: 7, VisitorID: 9, Type: event.TypePageview,
			URL: "https://example.com/", Path: "/", Host: "example.com", Channel: "direct", EntryPath: "/", Country: "DE", Consent: true},
		{OrgID: 1, SiteID: 1, Timestamp: now.Add(time.Second), EventID: uuid.New(), SessionID: 7, VisitorID: 9,
			Type: event.TypeEvent, Name: "signup", Value: 12.5, Props: map[string]string{"plan": "pro"}},
		{OrgID: 2, SiteID: 3, Timestamp: now, EventID: uuid.New(), Type: event.TypeOutlink, Name: "https://other.example/"},
	}
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	retry := []event.Event{events[2], events[0], events[1]} // same set, other order: dropped at insert
	if err := db.WriteEvents(ctx, retry); err != nil {
		t.Fatal(err)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events").Scan(&n); err != nil || n != 3 {
		t.Fatalf("count without FINAL = %d, %v; want 3 (retried batch deduplicated at insert)", n, err)
	}
	// sessions_mv: the dropped retry never reached the view either.
	visit := func() (actions, pageviews, events uint64, start, end time.Time, country string) {
		if err := db.Conn.QueryRow(ctx, "SELECT actions, pageviews, events, start, end, country FROM visits FINAL WHERE org_id = 1 AND site_id = 1 AND session_id = 7").
			Scan(&actions, &pageviews, &events, &start, &end, &country); err != nil {
			t.Fatal(err)
		}
		return
	}
	if a, pv, ev, s, e, c := visit(); a != 2 || pv != 1 || ev != 1 || !s.Equal(now) || !e.Equal(now.Add(time.Second)) || c != "DE" {
		t.Errorf("visit row = %d actions, %d pageviews, %d events, %v .. %v, %q", a, pv, ev, s, e, c)
	}
	if err := db.WriteEvents(ctx, events[:1]); err != nil { // queue redelivery in another batch: merged away
		t.Fatal(err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events FINAL").Scan(&n); err != nil || n != 3 {
		t.Fatalf("count = %d, %v; want 3 (redelivery deduplicated)", n, err)
	}
	// The documented duplicate ceiling: sessions keep a redelivered action (AggregatingMergeTree sums it).
	if a, pv, _, _, _, _ := visit(); a != 3 || pv != 2 {
		t.Errorf("after redelivery: %d actions, %d pageviews; want 3, 2 (the documented over-count)", a, pv)
	}
	var plan string
	var consent uint8
	if err := db.Conn.QueryRow(ctx, "SELECT props['plan'] FROM events WHERE name = 'signup'").Scan(&plan); err != nil || plan != "pro" {
		t.Errorf("props = %q, %v", plan, err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT consent FROM events FINAL WHERE event_id = ?", dup).Scan(&consent); err != nil || consent != 1 {
		t.Errorf("consent = %d, %v", consent, err)
	}
	var entry string
	if err := db.Conn.QueryRow(ctx, "SELECT entry_path FROM events FINAL WHERE event_id = ?", dup).Scan(&entry); err != nil || entry != "/" {
		t.Errorf("entry_path = %q, %v", entry, err)
	}
	if _, err := db.DeleteEventsBefore(ctx, 1, 1, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM visits WHERE org_id = 1 AND site_id = 1").Scan(&n); err != nil || n != 0 {
		t.Errorf("sessions after retention delete = %d, %v; want 0", n, err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM visits WHERE org_id = 2").Scan(&n); err != nil || n != 1 {
		t.Errorf("other org's sessions = %d, %v; want 1", n, err)
	}

	// ING-7: a site with bot hits only (Cloudflare without pageviews) is found by the orphan sweep and loses its old
	// hits to retention, although it has no events.
	if err := db.WriteBotHits(ctx, []event.BotRow{{OrgID: 5, SiteID: 8, Timestamp: now.Add(-48 * time.Hour), HitID: uuid.New(),
		Bot: "GPTBot", Category: "ai", Path: "/", Source: event.BotSourceCloudFront}}); err != nil {
		t.Fatal(err)
	}
	refs, err := db.EventSites(ctx)
	if err != nil || !slices.ContainsFunc(refs, func(s sites.Site) bool { return s.OrgID == 5 && s.ID == 8 }) {
		t.Errorf("event sites = %v, %v; want the bot-only site 5/8", refs, err)
	}
	if n, err := db.DeleteEventsBefore(ctx, 5, 8, now.Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("retention of the bot-only site: %d, %v", n, err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM bot_hits WHERE org_id = 5 AND site_id = 8").Scan(&n); err != nil || n != 0 {
		t.Errorf("old bot hits after retention = %d, %v; want 0", n, err)
	}
}
