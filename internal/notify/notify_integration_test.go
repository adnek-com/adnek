//go:build integration

// External test package: it wires the real Postgres and ClickHouse stores and the semantic engine (the production
// package does not), an httptest webhook receiver and a recording mail sender.
package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

type outbox struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (o *outbox) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, m)
	return nil
}

func TestIntegrationNotify(t *testing.T) {
	ctx := authz.System(t.Context()) // seeding and checks act as the operator (every org, row-level security)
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

	// Org with a site, a verified owner, an unverified member, and another org.
	org, _ := pg.CreateOrg(ctx, "Acme")
	site, err := pg.CreateSite(ctx, org.ID, "Shop", "shop.example", "UTC", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := pg.CreateOrg(ctx, "Other")
	verified := time.Now()
	owner, err := pg.CreateUser(ctx, iam.User{Email: "owner@acme.example", EmailVerifiedAt: &verified, Name: "Owner", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.AddMembership(ctx, org.ID, owner.ID, authz.Membership{Role: authz.RoleOwner}, 0); err != nil {
		t.Fatal(err)
	}
	unverified, _ := pg.CreateUser(ctx, iam.User{Email: "new@acme.example", Name: "New", Status: "active", Locale: "en"})
	_ = pg.AddMembership(ctx, org.ID, unverified.ID, authz.Membership{Role: authz.RoleViewer}, 0)

	// Pageviews: 200 the day before yesterday, 50 yesterday (UTC). "Now" is today 12:00.
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(12 * time.Hour)
	var evs []event.Event
	for day, n := range map[int]int{2: 200, 1: 50} {
		for i := range n {
			evs = append(evs, event.Event{OrgID: org.ID, SiteID: site.ID, EventID: uuid.New(), SessionID: uint64(day*1000 + i),
				VisitorID: uint64(i), Timestamp: now.Add(-time.Duration(day)*24*time.Hour + time.Duration(i)*time.Second),
				Type: event.TypePageview, Path: "/", URL: "https://shop.example/", Channel: "direct"})
		}
	}
	if err := ch.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	// Webhook receiver (loopback: the test client allows it; production uses egress.PublicIP).
	var mu sync.Mutex
	var hooks []http.Header
	var bodies [][]byte
	status := http.StatusOK
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		hooks, bodies = append(hooks, r.Header.Clone()), append(bodies, b)
		w.WriteHeader(status)
	}))
	defer ts.Close()
	tlsCfg := ts.Client().Transport.(*http.Transport).TLSClientConfig

	cat := semantic.DefaultCatalog()
	eng := semantic.NewEngine(ch.Conn, cat, 30*time.Second)
	eng.UseGoals(pg, time.Second)
	sealer, _ := iam.NewSealer(make([]byte, 32))
	box := &outbox{}
	clock := now
	svc := &notify.Service{Store: pg, Events: pg, Sites: pg, Users: pg, Goals: pg, Orgs: pg, Catalog: cat,
		Runner: querylimit.New(2, time.Second).Runner(eng), Mail: box, Sealer: sealer, BaseURL: "https://adnek.example",
		HTTP: egress.NewClient(5*time.Second, func(netip.Addr) bool { return true }, tlsCfg),
		Now:  func() time.Time { return clock }}
	job := &notify.Job{Svc: svc}

	c, secret, err := svc.NewChannel(ctx, org.ID, "#ops", notify.KindWebhook, ts.URL+"/hook", "", owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.NewChannel(ctx, org.ID, "#ops", notify.KindSlack, "https://hooks.slack.com/x", "", owner.ID); !errors.Is(err, notify.ErrExists) {
		t.Errorf("duplicate channel name: %v", err)
	}
	if _, err := pg.GetChannel(ctx, other.ID, c.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("channel of another org: %v", err)
	}
	rule := notify.AlertRule{Metric: "pageviews", Period: notify.PeriodDay, Condition: notify.Below, Threshold: 100}
	a, err := pg.CreateAlert(ctx, notify.Alert{OrgID: org.ID, SiteID: site.ID, Name: "Low traffic", AlertRule: rule, Enabled: true,
		State: notify.StateOK, Channels: notify.Targets{MemberIDs: []int64{owner.ID, unverified.ID}, ChannelIDs: []int64{c.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.CreateAlert(ctx, notify.Alert{OrgID: other.ID, SiteID: site.ID, Name: "x", AlertRule: rule}); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("alert on another org's site: %v", err)
	}
	if usage, _ := pg.ChannelUsage(ctx, org.ID); usage[c.ID] != 1 {
		t.Errorf("channel usage %v", usage)
	}

	// Preview: 30 daily points, fired once (yesterday).
	p, err := svc.PreviewAlert(ctx, site, rule)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Points) != 30 || p.Points[29].Value != 50 || p.Points[28].Value != 200 || !p.Points[29].Fired || p.Fires < 1 {
		t.Errorf("preview fires=%d last=%+v", p.Fires, p.Points[len(p.Points)-1])
	}

	// Run 1: fires; the owner gets an email, the unverified member a failed row, the webhook a signed post.
	if ran, err := job.RunOnce(ctx); !ran || err != nil {
		t.Fatalf("run: %v %v", ran, err)
	}
	a, _ = pg.GetAlert(ctx, org.ID, a.ID)
	if a.State != notify.StateFiring || a.LastValue == nil || *a.LastValue != 50 || a.LastFiredAt == nil {
		t.Errorf("alert after run 1: %+v", a)
	}
	if len(box.msgs) != 1 || box.msgs[0].To != "owner@acme.example" || !strings.Contains(box.msgs[0].Subject, "Pageviews below 100 per day on Shop") ||
		!strings.Contains(box.msgs[0].HTML, "50") {
		t.Fatalf("emails %+v", box.msgs)
	}
	if len(hooks) != 1 {
		t.Fatalf("webhooks %d", len(hooks))
	}
	sig := hooks[0].Get("adnek-Signature")
	ts1, v1, _ := strings.Cut(strings.TrimPrefix(sig, "t="), ",v1=")
	if v1 != notify.Sign([]byte(secret), ts1, bodies[0]) || hooks[0].Get("adnek-Event") != "alert.fired" {
		t.Errorf("signature %q", sig)
	}
	var payload notify.WebhookPayload
	_ = json.Unmarshal(bodies[0], &payload)
	if payload.Value != 50 || payload.PreviousValue != 200 || payload.Site.ID != site.ID || payload.Org.Name != "Acme" {
		t.Errorf("payload %+v", payload)
	}
	log, _ := pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: org.ID, AlertID: a.ID, Limit: 10})
	statuses := map[string]string{}
	for _, d := range log {
		statuses[d.Target] = d.Status + ":" + d.Error
	}
	if len(log) != 3 || !strings.HasPrefix(statuses["owner@acme.example"], "sent") || !strings.HasPrefix(statuses["#ops"], "sent") ||
		!strings.Contains(statuses["new@acme.example"], "not verified") {
		t.Errorf("delivery log %v", statuses)
	}
	if others, _ := pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: other.ID, Limit: 10}); len(others) != 0 {
		t.Errorf("other org sees %d deliveries", len(others))
	}

	// Run 2, same time: the period was evaluated, nothing new. Then a day later: 0 pageviews still holds (no
	// re-fire). With a threshold of 10 it resolves: one "back to normal" notice.
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(24 * time.Hour)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(box.msgs) != 1 || len(hooks) != 1 {
		t.Fatalf("re-fired: %d emails, %d hooks", len(box.msgs), len(hooks))
	}
	a.Threshold = -1 // "below -1" never holds: resolves on the next period
	if _, err := pg.UpdateAlert(ctx, a); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(48 * time.Hour)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	a, _ = pg.GetAlert(ctx, org.ID, a.ID)
	if a.State != notify.StateOK || len(box.msgs) != 2 || !strings.HasPrefix(box.msgs[1].Subject, "Back to normal") {
		t.Errorf("resolve: state %s, %d emails", a.State, len(box.msgs))
	}

	// A failing webhook is retried with backoff, then delivered.
	status = http.StatusServiceUnavailable
	d, err := svc.TestChannel(ctx, c)
	if err != nil || d.Status != notify.StatusFailed || !strings.Contains(d.Error, "503") {
		t.Errorf("test to failing channel: %+v %v", d, err)
	}
	if err := pg.InsertDeliveries(ctx, []notify.Delivery{{OrgID: org.ID, AlertID: &a.ID, ChannelID: &c.ID, Event: notify.EventFired,
		Kind: notify.KindWebhook, Target: "#ops", Status: notify.StatusPending, NextAttemptAt: &clock, Payload: []byte(`{"type":"alert.fired"}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	pending, _ := pg.PendingDeliveries(ctx, clock.Add(2*time.Minute), 10)
	if len(pending) != 1 || pending[0].Attempts != 1 || pending[0].NextAttemptAt.Sub(clock) != time.Minute {
		t.Fatalf("retry row %+v", pending)
	}
	status = http.StatusOK
	clock = clock.Add(2 * time.Minute)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if left, _ := pg.PendingDeliveries(ctx, clock.Add(time.Hour), 10); len(left) != 0 {
		t.Errorf("still pending: %+v", left)
	}

	// Weekly report, CSV attached: due at once (no last period), sent to the verified owner only.
	r := notify.Report{OrgID: org.ID, ReportFields: notify.ReportFields{Name: "Weekly", SiteIDs: []uint32{site.ID}, Period: notify.Daily,
		SendHour: 0, Timezone: "UTC", CSV: true, MemberIDs: []int64{owner.ID}, Enabled: true,
		Sections: []notify.Section{{Kind: "kpis", Metrics: []string{"pageviews", "visitors"}},
			{Kind: "top", Dimension: "page", Metrics: []string{"pageviews"}, Limit: 5}}}}
	if notify.InitialPeriod(r, clock) == nil {
		t.Error("a daily report created after its send hour starts with the latest period as sent")
	}
	r.Period, r.PDF = notify.Weekly, true
	r, err = pg.CreateReport(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	html, _, err := svc.PreviewReport(ctx, r, "")
	if err != nil || !strings.Contains(html, "Key figures") || !strings.Contains(html, "Pageviews") {
		t.Errorf("preview: %v", err)
	}
	n := len(box.msgs)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(box.msgs) != n+1 || !strings.HasPrefix(box.msgs[n].Subject, "Weekly report: ") || len(box.msgs[n].Attachments) != 3 ||
		box.msgs[n].Attachments[2].ContentType != "application/pdf" || !strings.HasPrefix(string(box.msgs[n].Attachments[2].Data), "%PDF-") {
		t.Fatalf("report email %+v", box.msgs[n:])
	}
	if _, err := job.RunOnce(ctx); err != nil || len(box.msgs) != n+1 {
		t.Errorf("report sent twice: %v", err)
	}
	r, _ = pg.GetReport(ctx, org.ID, r.ID)
	if r.LastPeriod == nil || r.LastSentAt == nil {
		t.Errorf("report not marked: %+v", r)
	}

	// Event webhooks: a goal reached twice in one visit, an order and a refund post once each, also when the ingest batch is
	// handed to the hook again (a queue redelivery).
	g, err := pg.CreateGoal(ctx, org.ID, sites.Goal{SiteID: site.ID, Name: "Signup", MatchType: sites.MatchPathEquals, MatchValue: "/thanks"})
	if err != nil {
		t.Fatal(err)
	}
	wh, err := pg.CreateEventWebhook(ctx, notify.EventWebhook{OrgID: org.ID, SiteID: site.ID, ChannelID: c.ID,
		Events: []string{notify.EventGoal, notify.EventOrder, notify.EventRefund}, GoalIDs: []int64{g.ID}, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.CreateEventWebhook(ctx, notify.EventWebhook{OrgID: org.ID, SiteID: site.ID, ChannelID: c.ID, Events: []string{notify.EventOrder}}); !errors.Is(err, notify.ErrExists) {
		t.Errorf("second webhook of the same channel: %v", err)
	}
	hook := &notify.EventHook{Store: pg, Goals: pg, Orgs: pg, BaseURL: "https://adnek.example",
		Site: func(id uint32) (sites.Site, bool) { return site, id == site.ID }}
	batch := []event.Event{
		{OrgID: org.ID, SiteID: site.ID, SessionID: 77, Timestamp: clock, Type: event.TypePageview, Path: "/thanks"},
		{OrgID: org.ID, SiteID: site.ID, SessionID: 77, Timestamp: clock, Type: event.TypePageview, Path: "/thanks"},
		{OrgID: org.ID, SiteID: site.ID, SessionID: 77, Timestamp: clock, Type: event.TypeOrder,
			Ecommerce: &event.Ecommerce{OrderID: "A-1", Revenue: 99.5}},
		{OrgID: org.ID, SiteID: site.ID, SessionID: 77, Timestamp: clock, Type: event.TypeRefund, Props: map[string]string{event.PropRefundID: "R-1"},
			Ecommerce: &event.Ecommerce{OrderID: "A-1", Revenue: -20}},
	}
	for range 2 {
		if err := hook.Events(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	if log, _ := pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: org.ID, WebhookID: wh.ID, Limit: 10}); len(log) != 3 {
		t.Fatalf("event deliveries %d", len(log))
	}
	h0 := len(hooks)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(hooks) != h0+3 {
		t.Fatalf("event posts %d", len(hooks)-h0)
	}
	types := map[string]string{}
	for i, hd := range hooks[h0:] {
		types[hd.Get("adnek-Event")] = hd.Get("Idempotency-Key")
		if ts, v1, _ := strings.Cut(strings.TrimPrefix(hd.Get("adnek-Signature"), "t="), ",v1="); v1 != notify.Sign([]byte(secret), ts, bodies[h0+i]) {
			t.Errorf("event signature %q", hd.Get("adnek-Signature"))
		}
	}
	if !strings.HasPrefix(types["goal.reached"], "evt_") || !strings.HasPrefix(types["order.created"], "evt_") || !strings.HasPrefix(types["refund.created"], "evt_") {
		t.Errorf("event posts %v", types)
	}
	if d, err := svc.TestEventWebhook(ctx, wh, site); err != nil || d.Status != notify.StatusSent || d.WebhookID == nil {
		t.Errorf("test event webhook: %+v %v", d, err)
	}
	// ADNEK_WEBHOOK_MAX_PER_HOUR: 3 deliveries exist, a cap of 4 keeps one more order; the others are counted in
	// one failed row of the hour.
	capped := &notify.EventHook{Store: pg, Goals: pg, Orgs: pg, BaseURL: "https://adnek.example", MaxPerHour: 4, Now: func() time.Time { return clock },
		Site: func(id uint32) (sites.Site, bool) { return site, id == site.ID }}
	orderOf := func(id string) event.Event {
		return event.Event{OrgID: org.ID, SiteID: site.ID, SessionID: 78, VisitorID: 5, Timestamp: clock, Type: event.TypeOrder,
			Ecommerce: &event.Ecommerce{OrderID: id, Revenue: 1}}
	}
	if err := capped.Events(ctx, []event.Event{orderOf("B-1"), orderOf("B-2"), orderOf("B-3")}); err != nil {
		t.Fatal(err)
	}
	if err := capped.Events(ctx, []event.Event{orderOf("B-4")}); err != nil {
		t.Fatal(err)
	}
	log, _ = pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: org.ID, WebhookID: wh.ID, Limit: 10})
	var marks []string
	for _, d := range log {
		if d.Status == notify.StatusFailed {
			marks = append(marks, d.Error)
		}
	}
	if len(log) != 6 || len(marks) != 1 || !strings.HasPrefix(marks[0], "Dropped 3 events in this hour") { // 3 + test + B-1 + marker
		t.Errorf("capped deliveries %d, markers %q", len(log), marks)
	}

	// The outbox is read round robin across orgs: a backlog of one org does not hold back another.
	early := clock.Add(-time.Hour)
	var backlog []notify.Delivery
	for range 3 {
		backlog = append(backlog, notify.Delivery{OrgID: org.ID, Event: notify.EventFired, Kind: notify.KindWebhook, Target: "x",
			Status: notify.StatusPending, NextAttemptAt: &early})
	}
	backlog = append(backlog, notify.Delivery{OrgID: other.ID, Event: notify.EventFired, Kind: notify.KindWebhook, Target: "y",
		Status: notify.StatusPending, NextAttemptAt: &clock})
	if err := pg.InsertDeliveries(ctx, backlog); err != nil {
		t.Fatal(err)
	}
	if due, _ := pg.PendingDeliveries(ctx, clock, 2); len(due) != 2 || due[0].OrgID == due[1].OrgID {
		t.Errorf("pending deliveries not round robin: %+v", due)
	}
	if err := pg.DeleteChannel(ctx, org.ID, c.ID); err != nil { // cascades to the webhook and its log
		t.Fatal(err)
	}
	if ws, _ := pg.ListEventWebhooks(ctx, org.ID, site.ID); len(ws) != 0 {
		t.Errorf("webhooks after channel delete: %d", len(ws))
	}

	// Only one pod runs: a held lock makes RunOnce a no-op.
	unlock, ok, _ := pg.TryAdvisoryLock(ctx, notify.LockKey)
	if !ok {
		t.Fatal("lock")
	}
	if ran, _ := job.RunOnce(ctx); ran {
		t.Error("ran while another session holds the lock")
	}
	unlock()

	// Deleting the alert removes its log; deleting the channel keeps other rows.
	if err := pg.DeleteAlert(ctx, org.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if log, _ := pg.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: org.ID, AlertID: a.ID, Limit: 10}); len(log) != 0 {
		t.Errorf("log after delete: %d", len(log))
	}
	if err := pg.DeleteChannel(ctx, other.ID, c.ID); !errors.Is(err, notify.ErrNotFound) {
		t.Errorf("delete another org's channel: %v", err)
	}
}

// TestIntegrationConditions runs the unusual and tracking_stopped conditions through the job against real
// ClickHouse data: the semantic engine computes the baseline, site activity drives tracking_stopped.
func TestIntegrationConditions(t *testing.T) {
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
	site, err := pg.CreateSite(ctx, org.ID, "App", "app.example", "UTC", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	verified := time.Now()
	owner, _ := pg.CreateUser(ctx, iam.User{Email: "owner@acme.example", EmailVerifiedAt: &verified, Name: "Owner", Status: "active", Locale: "en"})
	if err := pg.AddMembership(ctx, org.ID, owner.ID, authz.Membership{Role: authz.RoleOwner}, 0); err != nil {
		t.Fatal(err)
	}

	// The same weekday of the six weeks before yesterday had about 100 pageviews; yesterday only 20, and nothing since.
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(12 * time.Hour)
	yesterday := now.Truncate(24 * time.Hour).Add(-24 * time.Hour)
	var evs []event.Event
	add := func(day time.Time, n int, sess uint64) {
		for i := range n {
			evs = append(evs, event.Event{OrgID: org.ID, SiteID: site.ID, EventID: uuid.New(), SessionID: sess + uint64(i), VisitorID: uint64(i),
				Timestamp: day.Add(time.Duration(i) * time.Minute), Type: event.TypePageview, Path: "/", URL: "https://app.example/", Channel: "direct"})
		}
	}
	for k := 1; k <= 6; k++ {
		add(yesterday.AddDate(0, 0, -7*k), 96+2*k, uint64(k)*1000)
	}
	add(yesterday, 20, 9000)
	if err := ch.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	box := &outbox{}
	clock := now
	svc := &notify.Service{Store: pg, Sites: pg, Users: pg, Goals: pg, Orgs: pg, Catalog: semantic.DefaultCatalog(),
		Runner: querylimit.New(2, time.Second).Runner(semantic.NewEngine(ch.Conn, semantic.DefaultCatalog(), 30*time.Second)),
		Activity: func(ctx context.Context, orgID uint32, _ ...uint32) (map[uint32]sites.Activity, error) {
			return ch.Activity(ctx, orgID)
		},
		Mail: box, BaseURL: "https://adnek.example", Now: func() time.Time { return clock }}
	job := &notify.Job{Svc: svc}

	unusual := notify.AlertRule{Metric: "pageviews", Period: notify.PeriodDay, Condition: notify.Unusual, Threshold: 3, MinChange: 10}
	stopped := notify.AlertRule{Metric: "visits", Period: notify.PeriodHour, Condition: notify.TrackingStopped, Threshold: 6}
	targets := notify.Targets{MemberIDs: []int64{owner.ID}, ChannelIDs: []int64{}}
	ua, err := pg.CreateAlert(ctx, notify.Alert{OrgID: org.ID, SiteID: site.ID, Name: "Odd", AlertRule: unusual, Enabled: true, State: notify.StateOK, Channels: targets})
	if err != nil {
		t.Fatal(err)
	}
	if ua.MinChange != 10 || ua.Condition != notify.Unusual {
		t.Errorf("stored rule %+v", ua.AlertRule)
	}
	sa, err := pg.CreateAlert(ctx, notify.Alert{OrgID: org.ID, SiteID: site.ID, Name: "Silent", AlertRule: stopped, Enabled: true, State: notify.StateOK, Channels: targets})
	if err != nil {
		t.Fatal(err)
	}

	// Previews: yesterday is unusual; tracking_stopped reports the latest event.
	p, err := svc.PreviewAlert(ctx, site, unusual)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Points); n != 30 || p.Points[n-1].Value != 20 || !p.Points[n-1].Fired {
		t.Errorf("unusual preview fires=%d last=%+v", p.Fires, p.Points[len(p.Points)-1])
	}
	if p, err := svc.PreviewAlert(ctx, site, stopped); err != nil || p.LastEventAt == nil || !p.LastEventAt.Equal(yesterday.Add(19*time.Minute)) {
		t.Errorf("stopped preview %+v %v", p, err)
	}

	// Run 1: both fire once.
	if ran, err := job.RunOnce(ctx); !ran || err != nil {
		t.Fatalf("run: %v %v", ran, err)
	}
	subjects := func() []string {
		var s []string
		for _, m := range box.msgs {
			s = append(s, m.Subject)
		}
		return s
	}
	if len(box.msgs) != 2 {
		t.Fatalf("emails %v", subjects())
	}
	for _, m := range box.msgs {
		switch m.Subject {
		case "Alert: Pageviews unusual for this weekday on App":
			if !strings.Contains(m.Body, "Pageviews, ") || !strings.Contains(m.Body, ": 20\n") || !strings.Contains(m.Body, "Expected 90 – 116") ||
				!strings.Contains(m.Body, "Typical: 103") {
				t.Errorf("unusual email:\n%s", m.Body)
			}
		case "Tracking stopped on App":
			if !strings.Contains(m.Body, "Alert after 6 h") {
				t.Errorf("stopped email:\n%s", m.Body)
			}
		default:
			t.Errorf("unexpected email %q", m.Subject)
		}
	}
	sa, _ = pg.GetAlert(ctx, org.ID, sa.ID)
	if sa.State != notify.StateFiring || sa.LastValue == nil || *sa.LastValue < 12 {
		t.Errorf("stopped alert %+v", sa)
	}

	// Run 2, ten minutes later: still stopped, no repeat.
	clock = now.Add(10 * time.Minute)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(box.msgs) != 2 {
		t.Fatalf("repeat: %v", subjects())
	}

	// Run 3: an event arrives, tracking resumes (one message); the unusual day is not re-evaluated.
	if err := ch.WriteEvents(ctx, []event.Event{{OrgID: org.ID, SiteID: site.ID, EventID: uuid.New(), SessionID: 99999, VisitorID: 1,
		Timestamp: now.Add(12 * time.Minute), Type: event.TypePageview, Path: "/", URL: "https://app.example/", Channel: "direct"}}); err != nil {
		t.Fatal(err)
	}
	clock = now.Add(15 * time.Minute)
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := subjects(); len(got) != 3 || got[2] != "Tracking resumed on App" {
		t.Fatalf("resume: %v", got)
	}
	if sa, _ = pg.GetAlert(ctx, org.ID, sa.ID); sa.State != notify.StateOK {
		t.Errorf("after resume %+v", sa)
	}
	if ua, _ = pg.GetAlert(ctx, org.ID, ua.ID); ua.State != notify.StateFiring || ua.LastValue == nil || *ua.LastValue != 20 {
		t.Errorf("unusual alert %+v", ua)
	}
}
