//go:build integration

package notify_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// TestIntegrationErrorGroups runs the new_error_group alert and the error_group webhook through the job against real
// ClickHouse exceptions and Postgres triage states: a new group and a regressed one notify, an old open one and an
// ignored new one never do, and a second run adds nothing.
func TestIntegrationErrorGroups(t *testing.T) {
	ctx := authz.System(t.Context())
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, _ := pgc.ConnectionString(ctx, "sslmode=disable")
	chURL, _ := chc.ConnectionString(ctx)
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, chURL); err != nil {
		t.Fatal(err)
	}
	pg, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	ch, err := clickhouse.Open(ctx, chURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Close() })

	org, _ := pg.CreateOrg(ctx, "Acme")
	site, err := pg.CreateSite(ctx, org.ID, "Shop", "shop.example", "UTC", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	verified := time.Now()
	owner, _ := pg.CreateUser(ctx, iam.User{Email: "owner@acme.example", EmailVerifiedAt: &verified, Name: "Owner", Status: "active", Locale: "en"})
	if err := pg.AddMembership(ctx, org.ID, owner.ID, authz.Membership{Role: authz.RoleOwner}, 0); err != nil {
		t.Fatal(err)
	}

	// Exceptions five minutes before the hour: in the last complete hour and in the webhook scan window.
	hour := time.Now().UTC().Truncate(time.Hour)
	now, recent := hour.Add(50*time.Minute), hour.Add(-5*time.Minute)
	const newFP, oldFP, ignoredFP, resolvedFP = "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb", "cccccccccccccccc", "dddddddddddddddd"
	const returnedFP = "eeeeeeeeeeeeeeee" // silent for 20 days, then back: new again
	exc := func(fp string, at time.Time) event.Event {
		return event.Event{OrgID: org.ID, SiteID: site.ID, EventID: uuid.New(), SessionID: 1, VisitorID: 1, Timestamp: at,
			Type: event.TypeException, Name: "TypeError", Path: "/", URL: "https://shop.example/",
			Props: map[string]string{event.PropFingerprint: fp, event.PropMessage: "boom " + fp[:1], event.PropSource: "browser"}}
	}
	if err := ch.WriteEvents(ctx, []event.Event{exc(newFP, recent), exc(oldFP, hour.AddDate(0, 0, -3)), exc(oldFP, recent),
		exc(ignoredFP, recent), exc(resolvedFP, hour.AddDate(0, 0, -3)), exc(resolvedFP, recent),
		exc(returnedFP, hour.AddDate(0, 0, -20)), exc(returnedFP, recent)}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SetErrorGroupState(ctx, sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: ignoredFP, State: sites.ErrorIgnored}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SetErrorGroupState(ctx, sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: resolvedFP, State: sites.ErrorResolved}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool.Exec(ctx, "UPDATE error_groups SET updated_at = $1 WHERE fingerprint = $2", hour.AddDate(0, 0, -2), resolvedFP); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(ch.Conn, semantic.DefaultCatalog(), 30*time.Second)
	eng.UseErrorStates(pg)
	sealer, _ := iam.NewSealer(make([]byte, 32))
	box := &outbox{}
	svc := &notify.Service{Store: pg, Events: pg, Sites: pg, Users: pg, Orgs: pg, Catalog: semantic.DefaultCatalog(),
		Runner: querylimit.New(2, time.Second).Runner(eng), ErrorGroups: querylimit.Org(querylimit.New(2, time.Second), eng.ErrorGroups),
		Mail: box, Sealer: sealer, BaseURL: "https://adnek.example", Now: func() time.Time { return now }}
	job := &notify.Job{Svc: svc}

	rule := notify.AlertRule{Metric: "exceptions", Period: notify.PeriodHour, Condition: notify.NewErrorGroup}
	if _, err := pg.CreateAlert(ctx, notify.Alert{OrgID: org.ID, SiteID: site.ID, Name: "New errors", AlertRule: rule, Enabled: true,
		State: notify.StateOK, Channels: notify.Targets{MemberIDs: []int64{owner.ID}, ChannelIDs: []int64{}}}); err != nil {
		t.Fatal(err)
	}
	c, _, err := svc.NewChannel(ctx, org.ID, "#errors", notify.KindWebhook, "https://hooks.example/errors", "", owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	wh, err := pg.CreateEventWebhook(ctx, notify.EventWebhook{OrgID: org.ID, SiteID: site.ID, ChannelID: c.ID,
		Events: []string{notify.EventErrorGroup}, GoalIDs: []int64{}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 { // the second run finds the hour evaluated and the webhook rows queued
		if ran, err := job.RunOnce(ctx); !ran || err != nil {
			t.Fatalf("run: %v %v", ran, err)
		}
		now = now.Add(errorScanEvery)
	}
	if len(box.msgs) != 1 {
		t.Fatalf("%d emails, want one", len(box.msgs))
	}
	m := box.msgs[0]
	if m.Subject != "New errors on Shop" || !strings.Contains(m.Body, "TypeError: boom a · 1 event · new") ||
		!strings.Contains(m.Body, "TypeError: boom d · 1 event · back after being resolved") ||
		!strings.Contains(m.Body, "TypeError: boom e · 1 event · new") ||
		strings.Contains(m.Body, "boom b") || strings.Contains(m.Body, "boom c") {
		t.Errorf("email %q:\n%s", m.Subject, m.Body)
	}
	log, err := pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: org.ID, WebhookID: wh.ID, Limit: 10})
	if err != nil || len(log) != 3 {
		t.Fatalf("webhook deliveries %+v %v", log, err)
	}
	for _, d := range log {
		if d.Event != notify.EventErrorGroup {
			t.Errorf("delivery event %q", d.Event)
		}
	}
	pending, err := pg.PendingDeliveries(ctx, now.Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, d := range pending {
		var p notify.EventPayload
		payload, err := pg.DeliveryPayload(ctx, d.OrgID, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(payload, &p) == nil && p.ErrorGroup != nil {
			kinds[p.Type+":"+p.ErrorGroup.Fingerprint] = true
		}
	}
	if len(pending) > 0 && (!kinds["error_group.new:"+newFP] || !kinds["error_group.regressed:"+resolvedFP] || !kinds["error_group.new:"+returnedFP]) {
		t.Errorf("payloads %v", kinds)
	}
}

const errorScanEvery = 5 * time.Minute
