package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeEvents struct {
	EventStore
	hooks []EventWebhook
	rows  []Delivery
	keys  map[string]bool
}

func (f *fakeEvents) ActiveEventWebhooks(context.Context) ([]EventWebhook, error) {
	return f.hooks, nil
}

// InsertEventDeliveries skips existing (webhook, key) pairs like the unique index.
func (f *fakeEvents) InsertEventDeliveries(_ context.Context, ds []Delivery) error {
	for _, d := range ds {
		k := fmt.Sprint(*d.WebhookID, d.IdempotencyKey)
		if !f.keys[k] {
			f.keys[k] = true
			f.rows = append(f.rows, d)
		}
	}
	return nil
}

func (f *fakeEvents) QueuedEventKeys(_ context.Context, _ uint32, ids []int64, keys []string) (map[EventKey]bool, error) {
	out := map[EventKey]bool{}
	for _, id := range ids {
		for _, k := range keys {
			if f.keys[fmt.Sprint(id, k)] {
				out[EventKey{id, k}] = true
			}
		}
	}
	return out, nil
}

type fakeGoals []sites.Goal

func (f fakeGoals) ListGoalsByOrg(context.Context, uint32) ([]sites.Goal, error) { return f, nil }

func TestEventHook(t *testing.T) {
	store := &fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 7, ChannelID: 11, Events: []string{EventGoal, EventOrder}, ChannelKind: KindWebhook, ChannelName: "CRM"},
		{ID: 2, OrgID: 1, SiteID: 7, ChannelID: 12, Events: []string{EventGoal}, GoalIDs: []int64{21}, ChannelKind: KindSlack, ChannelName: "#sales"},
	}}
	site := sites.Site{ID: 7, OrgID: 1, Name: "Shop", Domain: "shop.example", Currency: "EUR"}
	h := &EventHook{Store: store, Site: func(id uint32) (sites.Site, bool) { return site, id == 7 },
		Goals: fakeGoals{
			{ID: 20, SiteID: 7, Name: "Signup", MatchType: sites.MatchPathEquals, MatchValue: "/thanks"},
			{ID: 21, SiteID: 7, Name: "Demo", MatchType: sites.MatchEventName, MatchValue: "demo"},
			{ID: 22, SiteID: 7, Name: "Old", MatchType: sites.MatchPathStartsWith, MatchValue: "/", Archived: true},
		}, BaseURL: "https://adnek.example"}
	at := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ev := func(typ, path, name string, session uint64) event.Event {
		return event.Event{OrgID: 1, SiteID: 7, Timestamp: at, SessionID: session, VisitorID: 99, Type: typ, Path: path, Name: name,
			Channel: "search", ReferrerHost: "www.google.com", Country: "DE", DeviceType: "mobile", City: "Berlin"}
	}
	order := ev(event.TypeOrder, "/checkout", "", 5)
	order.Ecommerce = &event.Ecommerce{OrderID: "A-1", Revenue: 129.9, Items: []event.Item{{SKU: "S1", Quantity: 1}}}
	forged := order // the same order id from another visitor (who sent it first) is another order
	forged.VisitorID = 98
	batch := []event.Event{
		ev(event.TypePageview, "/thanks", "", 5), ev(event.TypePageview, "/thanks", "", 5), // one conversion per visit
		ev(event.TypePageview, "/thanks", "", 6), // another visit
		ev(event.TypeEvent, "", "demo", 5),       // Demo: both webhooks
		ev(event.TypePageview, "/other", "", 5),  // no goal (Old is archived)
		forged,
		order,
		{OrgID: 2, SiteID: 7, Type: event.TypePageview, Path: "/thanks"}, // wrong org for the site
	}
	if err := h.Events(context.Background(), batch); err != nil {
		t.Fatal(err)
	}
	// CRM: Signup ×2 visits, Demo, 2 orders = 5; #sales: Demo only.
	count := map[int64]int{}
	for _, d := range store.rows {
		count[*d.WebhookID]++
	}
	if count[1] != 5 || count[2] != 1 {
		t.Fatalf("deliveries per webhook = %v, want CRM 5, #sales 1", count)
	}
	// A redelivered batch adds nothing.
	if err := h.Events(context.Background(), batch); err != nil || len(store.rows) != 6 {
		t.Fatalf("after redelivery: %d rows, %v", len(store.rows), err)
	}
	var orderPayload EventPayload
	for _, d := range store.rows {
		if d.Status != StatusPending || d.NextAttemptAt == nil || d.IdempotencyKey == "" {
			t.Fatalf("not a keyed pending row: %+v", d)
		}
		body := string(d.Payload)
		if strings.Contains(body, "Berlin") || strings.Contains(body, "session") || strings.Contains(body, "visitor_id") {
			t.Fatalf("payload leaks visitor data: %s", body)
		}
		if d.Event == EventOrder && d.IdempotencyKey == eventKey("order:%d:%s:%d", 7, "A-1", 99) {
			_ = json.Unmarshal(d.Payload, &orderPayload)
		}
		if d.Kind == KindSlack && !strings.Contains(body, "Goal reached: Demo") {
			t.Fatalf("slack text: %s", body)
		}
	}
	if orderPayload.Type != "order.created" || orderPayload.Order == nil || orderPayload.Order.ID != "A-1" ||
		orderPayload.ID != "evt_"+eventKey("order:%d:%s:%d", 7, "A-1", 99) || orderPayload.Visit.Country != "DE" ||
		orderPayload.Site.Currency != "EUR" || !strings.HasPrefix(orderPayload.URL, "https://adnek.example/sites/7?") {
		t.Fatalf("order payload: %+v", orderPayload)
	}
}

// TestEventHookRefunds: a booked refund (ingest's row: the order's time and visit, negative revenue) posts
// refund.created once per order and refund id, only to webhooks with refunds.
func TestEventHookRefunds(t *testing.T) {
	store := &fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 7, ChannelID: 11, Events: []string{EventOrder, EventRefund}, ChannelKind: KindWebhook, ChannelName: "CRM"},
		{ID: 2, OrgID: 1, SiteID: 7, ChannelID: 12, Events: []string{EventOrder}, ChannelKind: KindWebhook, ChannelName: "Orders"},
		{ID: 3, OrgID: 1, SiteID: 7, ChannelID: 13, Events: []string{EventRefund}, ChannelKind: KindSlack, ChannelName: "#finance", ChannelLang: "de"},
	}}
	site := sites.Site{ID: 7, OrgID: 1, Name: "Shop", Domain: "shop.example", Currency: "EUR"}
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	h := &EventHook{Store: store, Goals: fakeGoals{}, Site: func(id uint32) (sites.Site, bool) { return site, id == 7 },
		BaseURL: "https://adnek.example", Now: func() time.Time { return now }}
	refund := func(rid string, amount float64) event.Event {
		e := event.Event{OrgID: 1, SiteID: 7, Timestamp: time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC), SessionID: 5, VisitorID: 99,
			Type: event.TypeRefund, Channel: "search", Country: "DE", Ecommerce: &event.Ecommerce{OrderID: "A-1", Revenue: -amount, Currency: "EUR"}}
		if rid != "" {
			e.Props = map[string]string{event.PropRefundID: rid}
		}
		return e
	}
	batch := []event.Event{refund("R-1", 49.9), refund("R-2", 10), refund("", 129.9)}
	for range 2 { // a redelivered batch adds nothing
		if err := h.Events(context.Background(), batch); err != nil {
			t.Fatal(err)
		}
	}
	count := map[int64]int{}
	for _, d := range store.rows {
		count[*d.WebhookID]++
		if d.Event != EventRefund {
			t.Fatalf("event = %q", d.Event)
		}
	}
	if len(store.rows) != 6 || count[1] != 3 || count[2] != 0 || count[3] != 3 {
		t.Fatalf("deliveries per webhook = %v (%d rows), want CRM 3, Orders 0, #finance 3", count, len(store.rows))
	}
	var p EventPayload
	for _, d := range store.rows {
		if d.Kind == KindSlack && d.IdempotencyKey == eventKey("refund:%d:%s:%s", 7, "A-1", "R-1") &&
			!strings.Contains(string(d.Payload), "Erstattung") {
			t.Fatalf("slack text: %s", d.Payload)
		}
		if d.Kind == KindWebhook && d.IdempotencyKey == eventKey("refund:%d:%s:%s", 7, "A-1", "R-1") {
			_ = json.Unmarshal(d.Payload, &p)
		}
	}
	if p.Type != "refund.created" || p.Refund == nil || *p.Refund != (PayloadRefund{OrderID: "A-1", RefundID: "R-1", Amount: 49.9}) ||
		p.Order != nil || !p.OccurredAt.Equal(now) || p.Visit.Channel != "search" ||
		p.URL != "https://adnek.example/sites/7?from=2026-12-01&to=2026-12-01" {
		t.Fatalf("refund payload: %+v", p)
	}
}

func TestValidateEventWebhook(t *testing.T) {
	for _, w := range []EventWebhook{
		{Events: nil},
		{Events: []string{"pageview"}},
		{Events: []string{EventOrder}, GoalIDs: []int64{1}},
	} {
		if ValidateEventWebhook(w) == nil {
			t.Errorf("%+v passed", w)
		}
	}
	if err := ValidateEventWebhook(EventWebhook{Events: []string{EventGoal, EventOrder}, GoalIDs: []int64{1}}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateEventWebhook(EventWebhook{Events: []string{EventGoal, EventOrder, EventErrorGroup}}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateEventWebhook(EventWebhook{Events: []string{EventGoal, EventOrder, EventRefund, EventErrorGroup}}); err != nil {
		t.Fatal(err)
	}
}

func TestGoalMatchesManualAndVisitGoals(t *testing.T) {
	manual := sites.Goal{ID: 7, MatchType: sites.MatchManual}
	if !goalMatches(manual, event.Event{Type: event.TypeEvent, Name: "goal:7"}) || goalMatches(manual, event.Event{Type: event.TypeEvent, Name: "goal:70"}) {
		t.Error("manual goal: matches goal:7 only")
	}
	// Visit goals are decided over the whole visit: no webhook from a single action.
	if goalMatches(sites.Goal{ID: 8, MatchType: sites.MatchPagesPerVisit, MatchValue: "1"}, event.Event{Type: event.TypePageview, Path: "/"}) {
		t.Error("visit goal matched one action")
	}
}

func TestGoalMatchesConditionsAndPatterns(t *testing.T) {
	pro := sites.Goal{MatchType: sites.MatchEventName, MatchValue: "sub", Conditions: []sites.PropCondition{{Key: "plan", Op: "eq", Value: "pro"}}}
	if !goalMatches(pro, event.Event{Type: event.TypeEvent, Name: "sub", Props: map[string]string{"plan": "pro"}}) ||
		goalMatches(pro, event.Event{Type: event.TypeEvent, Name: "sub", Props: map[string]string{"plan": "free"}}) ||
		goalMatches(pro, event.Event{Type: event.TypeEvent, Name: "sub"}) {
		t.Error("event goal with conditions")
	}
	pat := sites.Goal{MatchType: sites.MatchPathMatches, MatchValue: "/blog/*/comments"}
	if !goalMatches(pat, event.Event{Type: event.TypePageview, Path: "/blog/a/b/comments"}) ||
		goalMatches(pat, event.Event{Type: event.TypePageview, Path: "/blog/a/comments/x"}) {
		t.Error("path pattern goal")
	}
}

// fakeCapped counts stored rows per webhook and keeps drop markers apart.
type fakeCapped struct {
	fakeEvents
	dropped []Delivery
}

func (f *fakeCapped) EventDeliveryCounts(context.Context, []int64) (map[int64]int, error) {
	m := map[int64]int{}
	for _, d := range f.rows {
		m[*d.WebhookID]++
	}
	return m, nil
}

func (f *fakeCapped) RecordDroppedEvents(_ context.Context, d Delivery) error {
	f.dropped = append(f.dropped, d)
	return nil
}

// Goal and order events come from browsers: one webhook gets at most MaxPerHour deliveries an hour, the rest are
// dropped into one failed marker per webhook and hour.
func TestEventHookCap(t *testing.T) {
	store := &fakeCapped{fakeEvents: fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 7, ChannelID: 11, Events: []string{EventOrder}, ChannelKind: KindWebhook, ChannelName: "CRM"},
	}}}
	site := sites.Site{ID: 7, OrgID: 1, Name: "Shop"}
	at := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	h := &EventHook{Store: store, Goals: fakeGoals{}, Site: func(uint32) (sites.Site, bool) { return site, true }, MaxPerHour: 2,
		Now: func() time.Time { return at }}
	var batch []event.Event
	for i := range 5 {
		batch = append(batch, event.Event{OrgID: 1, SiteID: 7, Timestamp: at, VisitorID: 1, Type: event.TypeOrder,
			Ecommerce: &event.Ecommerce{OrderID: fmt.Sprint("A-", i)}})
	}
	if err := h.Events(context.Background(), batch); err != nil {
		t.Fatal(err)
	}
	if len(store.rows) != 2 || len(store.dropped) != 1 {
		t.Fatalf("rows %d, markers %d; want 2 and 1", len(store.rows), len(store.dropped))
	}
	m := store.dropped[0]
	if m.Attempts != 3 || m.Status != StatusFailed || m.IdempotencyKey != "cap:2026-12-10T09" || !strings.Contains(m.Error, "{n}") {
		t.Errorf("marker %+v", m)
	}
}

func TestEscapeTeams(t *testing.T) {
	if got, want := escapeTeams("[x](https://evil.example) **b**\n# h"), `\[x\]\(https://evil\.example\) \*\*b\*\* \# h`; got != want {
		t.Errorf("escapeTeams = %q, want %q", got, want)
	}
	if got, want := escapeSlack("boom\nPage: /fake <x>"), "boom Page: /fake &lt;x&gt;"; got != want {
		t.Errorf("escapeSlack = %q, want %q", got, want)
	}
	// The alert card escapes user text too: site, rule and metric (goal names) must not render as links.
	n := testNotice()
	n.Site.Name, n.Metric = "[Open](https://evil.example)", "[Goal](https://evil.example)"
	if card := string(n.teams()); strings.Contains(card, "[Open](") || strings.Contains(card, "[Goal](") {
		t.Errorf("alert card leaves markdown links: %s", card)
	}
}
