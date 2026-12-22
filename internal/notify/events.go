package notify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Event webhooks: a site posts to a notification channel when a goal is reached
// (once per visit and goal), an order comes in (once per order id and visitor) or a refund is booked against an order
// (once per order and refund id). The ingest worker matches each batch before
// it is written and stores outbox rows keyed by event (a redelivered batch adds nothing); the notifications job
// sends them with the alerts' retries, SSRF guard and signature.

// Event webhook event kinds (EventWebhook.Events, Delivery.Event).
const (
	EventGoal   = "goal"
	EventOrder  = "order"
	EventRefund = "refund"
)

// EventWebhook subscribes a notification channel to a site's goal conversions and orders.
type EventWebhook struct {
	ID        int64     `json:"id"`
	OrgID     uint32    `json:"org_id"`
	SiteID    uint32    `json:"site_id"`
	ChannelID int64     `json:"channel_id" doc:"Notification channel of the org (Slack, Teams or a signed webhook)."`
	Events    []string  `json:"events" nullable:"false" doc:"goal (goal reached: once per visit and goal), order (once per order id), refund (a refund booked against an order: once per order and refund id) and/or error_group (an error group first seen or back after being resolved; never ignored groups)."`
	GoalIDs   []int64   `json:"goal_ids" nullable:"false" doc:"Goals that post goal reached; empty = every goal of the site."`
	Enabled   bool      `json:"enabled"`
	CreatedBy int64     `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	ChannelKind string `json:"-"` // set by ActiveEventWebhooks
	ChannelName string `json:"-"`
	ChannelLang string `json:"-"`
}

// EventStore is the Postgres side of event webhooks (a separate interface: notify.Store fakes stay small).
type EventStore interface {
	ListEventWebhooks(ctx context.Context, orgID, siteID uint32) ([]EventWebhook, error)
	GetEventWebhook(ctx context.Context, orgID uint32, id int64) (EventWebhook, error)
	CreateEventWebhook(ctx context.Context, w EventWebhook) (EventWebhook, error)
	UpdateEventWebhook(ctx context.Context, w EventWebhook) (EventWebhook, error)
	DeleteEventWebhook(ctx context.Context, orgID uint32, id int64) error
	// ActiveEventWebhooks returns every enabled webhook of every org with its channel's kind and name.
	ActiveEventWebhooks(ctx context.Context) ([]EventWebhook, error)
	// InsertEventDeliveries stores pending deliveries; a row whose (webhook, idempotency key) exists is skipped.
	InsertEventDeliveries(ctx context.Context, ds []Delivery) error
	// EventDeliveryCounts counts the deliveries of each webhook created within the last hour (database time), drop
	// markers excluded.
	EventDeliveryCounts(ctx context.Context, webhookIDs []int64) (map[int64]int, error)
	// RecordDroppedEvents adds d.Attempts dropped events to the failed marker row (webhook, d.IdempotencyKey),
	// creating it; "{n}" in d.Error becomes the row's total.
	RecordDroppedEvents(ctx context.Context, d Delivery) error
	// QueuedEventKeys returns the pairs of webhookIDs and keys that are already stored (queued, sent or failed).
	QueuedEventKeys(ctx context.Context, orgID uint32, webhookIDs []int64, keys []string) (map[EventKey]bool, error)
}

// EventKey is an event webhook delivery's identity: its webhook and idempotency key.
type EventKey struct {
	WebhookID int64
	Key       string
}

// ValidateEventWebhook checks events and goal ids (the caller checks that the channel and goals exist).
func ValidateEventWebhook(w EventWebhook) error {
	if len(w.Events) == 0 || len(w.Events) > 4 {
		return invalid("choose goal reached, orders, refunds, error groups or several of them")
	}
	for _, e := range w.Events {
		if e != EventGoal && e != EventOrder && e != EventRefund && e != EventErrorGroup {
			return invalid("unknown event %q", e)
		}
	}
	if len(w.GoalIDs) > 100 {
		return invalid("at most 100 goals")
	}
	if len(w.GoalIDs) > 0 && !slices.Contains(w.Events, EventGoal) {
		return invalid("goals need the goal reached event")
	}
	return nil
}

// occurrence is one thing that happened on a site, rendered for one channel kind.
type occurrence struct {
	lang      string // of the channel's text (i18n.EN or i18n.DE)
	Key       string // idempotency key (also the payload id)
	Type      string // goal.reached | order.created | refund.created | error_group.*
	Org       string
	Site      sites.Site
	At        time.Time
	Goal      *sites.Goal
	Order     *event.Ecommerce
	Refund    *event.Ecommerce // the booked refund row's: order id and the refunded amount as negative revenue
	RefundID  string
	Error     *semantic.ErrorGroup // error_group.new or error_group.regressed
	Path      string
	Channel   string
	RefHost   string
	UTMSource string
	UTMMedium string
	UTMCamp   string
	Country   string
	Device    string
	URL       string
}

// EventPayload is the JSON body of event webhooks (docs/api-and-mcp.md).
type EventPayload struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	CreatedAt  time.Time `json:"created_at"`
	OccurredAt time.Time `json:"occurred_at"`
	Org        struct {
		ID   uint32 `json:"id"`
		Name string `json:"name"`
	} `json:"org"`
	Site struct {
		ID       uint32 `json:"id"`
		Name     string `json:"name"`
		Domain   string `json:"domain"`
		Currency string `json:"currency"`
	} `json:"site"`
	Goal       *PayloadGoal       `json:"goal,omitempty"`
	Order      *PayloadOrder      `json:"order,omitempty"`
	Refund     *PayloadRefund     `json:"refund,omitempty"`
	ErrorGroup *PayloadErrorGroup `json:"error_group,omitempty"`
	Page       *PayloadPage       `json:"page,omitempty"`
	Visit      struct {
		Channel      string `json:"channel"`
		ReferrerHost string `json:"referrer_host"`
		UTMSource    string `json:"utm_source"`
		UTMMedium    string `json:"utm_medium"`
		UTMCampaign  string `json:"utm_campaign"`
		Country      string `json:"country"`
		DeviceType   string `json:"device_type"`
	} `json:"visit"`
	URL string `json:"url"`
}

// PayloadGoal is the goal of a goal.reached event; Value is the goal's revenue per conversion.
type PayloadGoal struct {
	ID    int64    `json:"id"`
	Name  string   `json:"name"`
	Value *float64 `json:"value"`
}

// PayloadOrder is the order of an order.created event (amounts in the site currency).
type PayloadOrder struct {
	ID       string       `json:"id"`
	Revenue  float64      `json:"revenue"`
	Subtotal float64      `json:"subtotal"`
	Tax      float64      `json:"tax"`
	Shipping float64      `json:"shipping"`
	Discount float64      `json:"discount"`
	Items    []event.Item `json:"items"`
}

// PayloadRefund is the refund of a refund.created event: the refunded order, the shop's refund id ("" without one)
// and the refunded amount (positive, in the site currency).
type PayloadRefund struct {
	OrderID  string  `json:"order_id"`
	RefundID string  `json:"refund_id"`
	Amount   float64 `json:"amount"`
}

// PayloadErrorGroup is the group of an error_group.new or error_group.regressed event. Type, message and releases are
// sent by the website, backend or app: untrusted text.
type PayloadErrorGroup struct {
	Fingerprint  string    `json:"fingerprint"`
	Type         string    `json:"type"`
	Message      string    `json:"message"`
	Source       string    `json:"source"`
	Events       uint64    `json:"events"`
	FirstSeen    time.Time `json:"first_seen"`
	FirstRelease string    `json:"first_release"`
	LastRelease  string    `json:"last_release"`
	State        string    `json:"state"`
}

// PayloadPage is the converting page of a goal.reached event (path only, no query string).
type PayloadPage struct {
	Path string `json:"path"`
}

func (o occurrence) webhook(now time.Time) []byte {
	var p EventPayload
	p.ID, p.Type, p.CreatedAt, p.OccurredAt = "evt_"+o.Key, o.Type, now.UTC(), o.At.UTC()
	p.Org.ID, p.Org.Name = o.Site.OrgID, o.Org
	p.Site.ID, p.Site.Name, p.Site.Domain, p.Site.Currency = o.Site.ID, o.Site.Name, o.Site.Domain, o.Site.Currency
	if g := o.Goal; g != nil {
		p.Goal = &PayloadGoal{g.ID, g.Name, g.Value}
	}
	if e := o.Order; e != nil {
		items := e.Items
		if items == nil {
			items = []event.Item{}
		}
		p.Order = &PayloadOrder{e.OrderID, e.Revenue, e.Subtotal, e.Tax, e.Shipping, e.Discount, items}
	}
	if e := o.Refund; e != nil {
		p.Refund = &PayloadRefund{e.OrderID, o.RefundID, -e.Revenue}
	}
	if g := o.Error; g != nil {
		p.ErrorGroup = &PayloadErrorGroup{g.Fingerprint, g.Type, g.Message, g.Source, g.Events, g.FirstSeen.UTC(), g.FirstRelease, g.LastRelease, g.State}
	}
	if o.Path != "" {
		p.Page = &PayloadPage{o.Path}
	}
	p.Visit.Channel, p.Visit.ReferrerHost, p.Visit.UTMSource, p.Visit.UTMMedium = o.Channel, o.RefHost, o.UTMSource, o.UTMMedium
	p.Visit.UTMCampaign, p.Visit.Country, p.Visit.DeviceType = o.UTMCamp, o.Country, o.Device
	p.URL = o.URL
	b, _ := json.Marshal(p)
	return b
}

// headline is the one-line summary: "Goal reached: Newsletter" / "New order 129.90 EUR".
func (o occurrence) headline() string {
	if g := o.Error; g != nil && g.Regressed {
		return o.t("Error is back: %s", g.Type)
	} else if g != nil {
		return o.t("New error: %s", g.Type)
	}
	if o.Order != nil {
		return o.t("New order %s", formatValue(o.lang, o.Order.Revenue, "currency", o.Site.Currency))
	}
	if o.Refund != nil {
		return o.t("Refund %s", formatValue(o.lang, -o.Refund.Revenue, "currency", o.Site.Currency))
	}
	return o.t("Goal reached: %s", o.Goal.Name)
}

func (o occurrence) t(key string, args ...any) string { return i18n.T(o.lang, key, args...) }

// facts are the label/value lines of Slack and Teams messages.
func (o occurrence) facts() [][2]string {
	var f [][2]string
	if g := o.Error; g != nil { // an error group is no visit: its own facts only
		f = append(f, [2]string{o.t("Message"), g.Message}, [2]string{o.t("Events"), fmt.Sprint(g.Events)})
		if g.LastRelease != "" {
			f = append(f, [2]string{o.t("Release"), g.LastRelease})
		}
		return f
	}
	if o.Order != nil {
		f = append(f, [2]string{o.t("Order"), o.Order.OrderID}, [2]string{o.t("Items"), fmt.Sprint(len(o.Order.Items))})
	}
	if o.Refund != nil {
		f = append(f, [2]string{o.t("Order"), o.Refund.OrderID})
		if o.RefundID != "" {
			f = append(f, [2]string{o.t("Refund"), o.RefundID})
		}
	}
	if o.Path != "" {
		f = append(f, [2]string{o.t("Page"), o.Path})
	}
	src := o.Channel
	if o.RefHost != "" {
		src += " (" + o.RefHost + ")"
	}
	if o.UTMCamp != "" {
		src += " · " + o.t("campaign %s", o.UTMCamp)
	}
	if src != "" {
		f = append(f, [2]string{o.t("Source"), src})
	}
	if o.Country != "" || o.Device != "" {
		f = append(f, [2]string{o.t("Visitor"), strings.Trim(o.Country+" · "+o.Device, " ·")})
	}
	return f
}

func (o occurrence) slack() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "*%s* · %s", escapeSlack(o.headline()), escapeSlack(o.Site.Name))
	for _, f := range o.facts() {
		fmt.Fprintf(&b, "\n%s: %s", f[0], escapeSlack(f[1]))
	}
	fmt.Fprintf(&b, "\n<%s|%s>", o.URL, o.t("Open the report"))
	out, _ := json.Marshal(map[string]any{"text": b.String()})
	return out
}

func (o occurrence) teams() []byte {
	facts := []any{}
	for _, f := range o.facts() {
		facts = append(facts, map[string]any{"title": f[0], "value": escapeTeams(f[1])})
	}
	card := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4",
		"body": []any{
			map[string]any{"type": "TextBlock", "text": escapeTeams(o.Site.Name), "isSubtle": true, "wrap": true},
			map[string]any{"type": "TextBlock", "text": escapeTeams(o.headline()), "size": "Large", "weight": "Bolder", "wrap": true},
			map[string]any{"type": "FactSet", "facts": facts},
		},
		"actions": []any{map[string]any{"type": "Action.OpenUrl", "title": o.t("Open the report"), "url": o.URL}},
	}
	b, _ := json.Marshal(map[string]any{"type": "message", "attachments": []any{
		map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card},
	}})
	return b
}

// escapeTeams backslash-escapes the Markdown of Adaptive Card text: paths, order ids, referrers and UTM values
// come from visitors' browsers and must not render as links or formatting in the channel.
func escapeTeams(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			r = ' '
		case strings.ContainsRune(`\`+"`*_~[]()<>#!|-+.{}", r):
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// delivery is the outbox row of o for webhook w (pending, keyed).
func (o occurrence) delivery(w EventWebhook, kind, target, event string, now time.Time) Delivery {
	d := Delivery{OrgID: w.OrgID, ChannelID: &w.ChannelID, WebhookID: &w.ID, Event: event, Kind: kind, Target: target,
		Status: StatusPending, NextAttemptAt: &now, IdempotencyKey: o.Key}
	switch kind {
	case KindSlack:
		d.Payload = o.slack()
	case KindTeams:
		d.Payload = o.teams()
	default:
		d.Payload = o.webhook(now)
	}
	return d
}

func eventKey(format string, a ...any) string {
	h := sha256.Sum256(fmt.Appendf(nil, format, a...))
	return hex.EncodeToString(h[:16])
}

// goalMatches reports whether e converts g (the conditions of semantic/goals.go).
func goalMatches(g sites.Goal, e event.Event) bool {
	switch g.MatchType {
	case sites.MatchPathEquals:
		return e.Type == event.TypePageview && e.Path == g.MatchValue
	case sites.MatchPathStartsWith:
		return e.Type == event.TypePageview && strings.HasPrefix(e.Path, g.MatchValue)
	case sites.MatchPathContains:
		return e.Type == event.TypePageview && strings.Contains(e.Path, g.MatchValue)
	case sites.MatchPathMatches:
		return e.Type == event.TypePageview && sites.PathMatches(g.MatchValue, e.Path)
	case sites.MatchEventName:
		return e.Type == event.TypeEvent && e.Name == g.MatchValue && sites.ConditionsMatch(g.Conditions, e.Props)

	case sites.MatchManual:
		return e.Type == event.TypeEvent && e.Name == fmt.Sprintf("goal:%d", g.ID)
	}
	// ponytail: visit goals (duration, pages) are decided over the whole visit, which one ingest batch does not
	// hold, so they fire no webhook; a per-visit state in the worker would be the upgrade.
	return false
}

// EventHook turns the events of an ingest batch into event webhook deliveries. Webhooks, goals and org names are
// cached for TTL; a failed refresh keeps the previous cache. ponytail: every enabled webhook of every org is
// cached in each worker; load per site on demand if that table grows past a few thousand rows.
type EventHook struct {
	Store   EventStore
	Goals   GoalSource
	Orgs    NameSource                         // nil: payloads carry no org name
	Site    func(id uint32) (sites.Site, bool) // the worker's site registry
	BaseURL string
	TTL     time.Duration // default 30 s
	// MaxPerHour caps the deliveries of one webhook in any hour (0: no cap): events are asserted by browsers, so
	// without it anybody could flood a receiver and the shared outbox. Events over it are dropped and counted in a
	// failed row of the delivery log (one per webhook and clock hour).
	MaxPerHour int
	Log        *slog.Logger
	Now        func() time.Time

	mu     sync.Mutex
	loaded time.Time
	bySite map[uint32][]EventWebhook
	goals  map[uint32][]sites.Goal // active goals by site
	orgs   map[uint32]string
}

func (h *EventHook) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *EventHook) refresh(ctx context.Context) {
	ttl := h.TTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	if h.bySite != nil && h.now().Sub(h.loaded) < ttl {
		return
	}
	h.loaded = h.now() // also after a failure: retry after ttl, not on every batch
	ws, err := h.Store.ActiveEventWebhooks(ctx)
	if err != nil {
		h.logger().Warn("event webhooks: load failed, using the previous list", "err", err)
		return
	}
	bySite, goals, orgs := map[uint32][]EventWebhook{}, map[uint32][]sites.Goal{}, map[uint32]string{}
	for _, w := range ws {
		bySite[w.SiteID] = append(bySite[w.SiteID], w)
		if _, ok := orgs[w.OrgID]; ok {
			continue
		}
		orgs[w.OrgID] = ""
		if h.Orgs != nil {
			orgs[w.OrgID], _ = h.Orgs.OrgName(ctx, w.OrgID)
		}
		gs, err := h.Goals.ListGoalsByOrg(ctx, w.OrgID)
		if err != nil {
			h.logger().Warn("event webhooks: load goals failed, using the previous list", "org", w.OrgID, "err", err)
			return
		}
		for _, g := range gs {
			if !g.Archived {
				goals[g.SiteID] = append(goals[g.SiteID], g)
			}
		}
	}
	h.bySite, h.goals, h.orgs = bySite, goals, orgs
}

func (h *EventHook) logger() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

// Events stores the outbox rows of a batch's goal conversions and orders. An error must fail the batch (the
// queue redelivers it; the idempotency keys keep the second pass from adding rows).
func (h *EventHook) Events(ctx context.Context, evs []event.Event) error {
	h.mu.Lock()
	h.refresh(ctx)
	bySite, goals, orgs := h.bySite, h.goals, h.orgs
	h.mu.Unlock()
	if len(bySite) == 0 {
		return nil
	}
	now := h.now()
	var ds []Delivery
	seen := map[string]bool{}
	for _, e := range evs {
		ws := bySite[e.SiteID]
		if len(ws) == 0 {
			continue
		}
		site, ok := h.Site(e.SiteID)
		if !ok || site.OrgID != e.OrgID {
			continue
		}
		base := occurrence{Org: orgs[e.OrgID], Site: site, At: e.Timestamp, Channel: e.Channel, RefHost: e.ReferrerHost,
			UTMSource: e.UTMSource, UTMMedium: e.UTMMedium, UTMCamp: e.UTMCampaign, Country: e.Country, Device: e.DeviceType}
		day := e.Timestamp.UTC().Format(time.DateOnly)
		base.URL = fmt.Sprintf("%s/sites/%d?from=%s&to=%s", strings.TrimRight(h.BaseURL, "/"), site.ID, day, day)
		var occ []occurrence
		var gids []int64
		if e.Type == event.TypeOrder && e.Ecommerce != nil && e.Ecommerce.OrderID != "" {
			o := base
			// The visitor is part of the key, like in ingest's order dedup: an order id claimed first by another
			// visitor must not swallow the real order's webhook.
			o.Type, o.Order = "order.created", e.Ecommerce
			o.Key = eventKey("order:%d:%s:%d", site.ID, e.Ecommerce.OrderID, e.VisitorID)
			occ, gids = append(occ, o), append(gids, 0)
		}
		if e.Type == event.TypeRefund && e.Ecommerce != nil {
			// Ingest books a refund with its order's time and visit (refunds.go there), so the report link opens the
			// order's day, where the revenue drops; it happened now. One refund per order and refund id.
			o := base
			o.Type, o.Refund, o.RefundID, o.At = "refund.created", e.Ecommerce, e.Props[event.PropRefundID], now
			o.Key = eventKey("refund:%d:%s:%s", site.ID, e.Ecommerce.OrderID, o.RefundID)
			occ, gids = append(occ, o), append(gids, 0)
		}
		for _, g := range goals[e.SiteID] {
			if goalMatches(g, e) {
				o := base
				o.Type, o.Goal, o.Path, o.Key = "goal.reached", &g, e.Path, eventKey("goal:%d:%d", g.ID, e.SessionID)
				occ, gids = append(occ, o), append(gids, g.ID)
			}
		}
		for i, o := range occ {
			ev := EventGoal
			if o.Order != nil {
				ev = EventOrder
			} else if o.Refund != nil {
				ev = EventRefund
			}
			for _, w := range ws {
				if !slices.Contains(w.Events, ev) || ev == EventGoal && len(w.GoalIDs) > 0 && !slices.Contains(w.GoalIDs, gids[i]) {
					continue
				}
				if k := fmt.Sprint(w.ID, o.Key); !seen[k] {
					seen[k] = true
					o.lang = w.ChannelLang
					ds = append(ds, o.delivery(w, w.ChannelKind, w.ChannelName, ev, now))
				}
			}
		}
	}
	_, err := queueEvents(ctx, h.Store, h.MaxPerHour, ds, now)
	return err
}

// queueEvents stores event webhook deliveries, at most maxPerHour per webhook in any hour (0: no cap); the rest are
// counted in the webhook's drop marker of the hour. It returns the stored ones.
func queueEvents(ctx context.Context, store EventStore, maxPerHour int, ds []Delivery, now time.Time) ([]Delivery, error) {
	if len(ds) == 0 {
		return nil, nil
	}
	ds, dropped, err := capped(ctx, store, maxPerHour, ds, now)
	if err != nil {
		return nil, err
	}
	for _, d := range dropped {
		if err := store.RecordDroppedEvents(ctx, d); err != nil {
			return nil, err
		}
	}
	if len(ds) == 0 {
		return nil, nil
	}
	return ds, store.InsertEventDeliveries(ctx, ds)
}

var droppedEventsTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_notify_event_deliveries_dropped_total",
	Help: "Event webhook deliveries dropped because their webhook reached ADNEK_WEBHOOK_MAX_PER_HOUR.",
})

// capped keeps at most maxPerHour deliveries per webhook within the last hour and returns the others as one drop
// marker per webhook. ponytail: the count is read before the insert, so parallel workers can overshoot the cap by a
// batch each, and a redelivered batch's rows count twice (they are already stored); a counter row per webhook and
// hour, updated in the insert's transaction, would be exact.
func capped(ctx context.Context, store EventStore, maxPerHour int, ds []Delivery, now time.Time) (kept, dropped []Delivery, err error) {
	if maxPerHour <= 0 {
		return ds, nil, nil
	}
	var ids []int64
	for _, d := range ds {
		if !slices.Contains(ids, *d.WebhookID) {
			ids = append(ids, *d.WebhookID)
		}
	}
	used, err := store.EventDeliveryCounts(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	marker := map[int64]int{} // webhook → index in dropped
	for _, d := range ds {
		id := *d.WebhookID
		if used[id] < maxPerHour {
			used[id]++
			kept = append(kept, d)
			continue
		}
		droppedEventsTotal.Inc()
		i, ok := marker[id]
		if !ok {
			i, marker[id] = len(dropped), len(dropped)
			dropped = append(dropped, Delivery{OrgID: d.OrgID, ChannelID: d.ChannelID, WebhookID: d.WebhookID, Event: d.Event,
				Kind: d.Kind, Target: d.Target, Status: StatusFailed, IdempotencyKey: "cap:" + now.UTC().Format("2006-01-02T15"),
				Error: fmt.Sprintf("Dropped {n} events in this hour: over the limit of %d deliveries per webhook and hour.", maxPerHour)})
		}
		dropped[i].Attempts++
	}
	return kept, dropped, nil
}

// TestEventWebhook posts a sample event of w (goal reached; without goals an order, or a refund when w has refunds
// but no orders) now and logs it.
func (s *Service) TestEventWebhook(ctx context.Context, w EventWebhook, site sites.Site) (Delivery, error) {
	if s.Events == nil {
		return Delivery{}, ErrUnavailable
	}
	c, err := s.Store.GetChannel(ctx, w.OrgID, w.ChannelID)
	if err != nil {
		return Delivery{}, err
	}
	now := s.now()
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	org, _ := s.orgName(ctx, w.OrgID, c.Language)
	day := now.UTC().Format(time.DateOnly)
	o := occurrence{lang: c.Language, Key: "test_" + hex.EncodeToString(id), Org: org, Site: site, At: now, Channel: "search",
		RefHost: "www.google.com", Country: "DE", Device: "desktop",
		URL: fmt.Sprintf("%s/sites/%d?from=%s&to=%s", strings.TrimRight(s.BaseURL, "/"), site.ID, day, day)}
	if slices.Contains(w.Events, EventGoal) {
		g := sites.Goal{ID: 0, SiteID: site.ID, Name: i18n.T(c.Language, "Example goal")}
		if s.Goals != nil {
			if gs, err := s.Goals.ListGoalsByOrg(ctx, w.OrgID); err == nil {
				for _, x := range gs {
					if x.SiteID == site.ID && !x.Archived && (len(w.GoalIDs) == 0 || slices.Contains(w.GoalIDs, x.ID)) {
						g = x
						break
					}
				}
			}
		}
		o.Type, o.Goal, o.Path = "goal.reached", &g, "/thank-you"
	} else if slices.Contains(w.Events, EventRefund) && !slices.Contains(w.Events, EventOrder) {
		o.Type, o.Refund, o.RefundID = "refund.created", &event.Ecommerce{OrderID: "TEST-1001", Revenue: -49.9}, "R-1"
	} else {
		o.Type, o.Order = "order.created", &event.Ecommerce{OrderID: "TEST-1001", Revenue: 129.9, Subtotal: 109.16,
			Tax: 20.74, Items: []event.Item{{SKU: "SKU-1", Name: "Example product", Price: 109.16, Quantity: 1}}}
	}
	d := o.delivery(w, c.Kind, c.Name, EventTest, now)
	d.IdempotencyKey = "" // test sends are not deduplicated
	ds, err := s.sendNow(ctx, []Delivery{d})
	if err != nil {
		return Delivery{}, err
	}
	return ds[0], nil
}
