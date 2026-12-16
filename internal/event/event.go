// Package event defines the event data model shared by collector, queue, worker and storage.
package event

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Event types.
const (
	TypePageview = "pageview"
	TypeEvent    = "event"
	TypeOutlink  = "outlink"
	TypeDownload = "download"

	// Ecommerce: they carry an Ecommerce payload.
	TypeProductView = "product_view"
	TypeCartUpdate  = "cart_update"
	TypeOrder       = "order"
	// TypeRefund books a refund against a stored order (order_id; the refund id in PropRefundID): ingest writes it
	// with the order's time and visit and a negative revenue, so revenue reports are net of refunds (refunds.go in
	// ingest). Passive: no action of its own.
	TypeRefund = "refund"

	// Tracking extensions.
	// TypeSearch is a site search without a pageview of its own (adnek('search', …)); its keyword, category and
	// result count are the props PropSearch, PropSearchCategory and PropSearchCount (also set on pageviews whose URL
	// carries a site search parameter, and by Matomo's search parameters).
	TypeSearch = "search"
	// TypeEngagement closes a pageview: the engaged (visible) time in DurationMS and, once per page load, the Web
	// Vitals as props (VitalProps). Sent when the page is hidden.
	TypeEngagement = "page_engagement"
	// TypeContentImpression and TypeContentInteraction are content tracking: a content block seen or clicked,
	// described by the props PropContentName, PropContentPiece and PropContentTarget.
	TypeContentImpression  = "content_impression"
	TypeContentInteraction = "content_interaction"
	// TypeForm and TypeMedia are form and media analytics (adnek-ext.js, docs/tracking/forms-and-media.md): Name is the
	// form or the media URL, PropAction what happened (FormActions, MediaActions). Passive: they never change visit
	// counts or bounce rates.
	TypeForm  = "form"
	TypeMedia = "media"

	// Apps (docs/tracking/mobile-apps.md): the first launch after an install or an update (passive, like engagement),
	// and an error a website, backend or app reported (passive, never opens a visit). An exception carries the type in
	// Name, the props PropMessage and PropFatal, and its stack trace in Raw.Stack; ingest adds PropFingerprint.
	TypeAppInstall = "app_install"
	TypeAppUpdate  = "app_update"
	TypeException  = "exception"

	// TypeHeatmap is a batch of heatmap data from one page (Raw.Heatmap, docs/tracking/heatmaps.md): never an events
	// row and never part of a visit; ingest writes it to the heatmaps table.
	TypeHeatmap = "heatmap"
)

// Reserved props of the tracking extensions.
const (
	PropSearch         = "search"
	PropSearchCategory = "search_cat"
	PropSearchCount    = "search_count"
	PropContentName    = "content_name"
	PropContentPiece   = "content_piece"
	PropContentTarget  = "content_target"

	PropPrevVersion = "prev_version" // app_update: the version before the update
	PropMessage     = "message"      // exception: the message (scrubbed by the collector)
	PropFatal       = "fatal"        // exception: "1" for a crash, else "0"
	PropFingerprint = "fingerprint"  // exception: the group (ingest, ExceptionFingerprint)
	// Error tracking for websites and backends (adnek-internal design/errors.md). The collector sets source from the
	// credential and kind (never from the client), release and env from the event's release/env fields and route
	// from a backend; ingest sets grouping, the version of the fingerprint algorithm.
	PropSource   = "source"   // exception: "browser", "server" or "app"
	PropRelease  = "release"  // exception: release of the code that raised it (≤ 64), apps fall back to app.version
	PropEnv      = "env"      // exception: environment, lower-case (≤ 32), e.g. production
	PropRoute    = "route"    // exception from a backend: route template such as /users/:id (≤ 200)
	PropGrouping = "grouping" // exception: fingerprint algorithm version, "2" for the per-format parser

	PropRefundID = "refund_id" // refund: the shop's refund id; one refund per order and refund id

	PropAction   = "action"   // form, media: what happened (FormActions, MediaActions)
	PropLast     = "last"     // form abandon: the last field touched
	PropField    = "f."       // form submit, abandon: prefix of the per-field props f.<field> = "ms,hesitation,focuses,corrections,invalid,position"
	PropProgress = "progress" // media progress: 25, 50, 75 or 100 (% of the length)
	PropMediaID  = "mid"      // media: the media's id on one page load (its events repeat the time watched in Value)
	PropLength   = "length"   // media: the length in seconds
)

// FormActions and MediaActions are the values of PropAction.
var (
	FormActions  = []string{"view", "start", "submit", "abandon"}
	MediaActions = []string{"impression", "play", "progress", "time"}
)

// Subscription events (docs/tracking/subscriptions.md): custom events (TypeEvent) with these names. Their props
// PropPlan, PropInterval, PropAmount and PropCurrency describe the plan; the collector moves the amount into the
// Ecommerce part (revenue columns, converted to the site currency like an order's).
const (
	SubscriptionStarted   = "subscription_started"   // a paid subscription starts without a trial
	TrialStarted          = "trial_started"          // a free trial starts
	TrialConverted        = "trial_converted"        // a trial turns into a paid subscription (its first payment)
	SubscriptionRenewed   = "subscription_renewed"   // a paid period renews
	SubscriptionCancelled = "subscription_cancelled" // the subscriber cancels (it ends with the paid period)
	SubscriptionRefunded  = "subscription_refunded"  // a subscription payment is refunded

	PropPlan     = "plan"
	PropInterval = "interval" // day, week, month (default), quarter or year
	PropAmount   = "amount"   // price of one interval, a decimal number
	PropCurrency = "currency" // ISO 4217; default the site currency
)

// SubscriptionEvents are the names of the subscription events.
var SubscriptionEvents = []string{SubscriptionStarted, TrialStarted, TrialConverted, SubscriptionRenewed,
	SubscriptionCancelled, SubscriptionRefunded}

// VitalProps are the Web Vitals props of an engagement event: LCP, INP, FCP and TTFB in milliseconds, CLS unitless.
var VitalProps = []string{"lcp", "inp", "cls", "fcp", "ttfb"}

// PassiveTypesSQL lists, as a ClickHouse IN list (trusted SQL), the event types that only annotate a visit and are
// no action of their own: they do not count as actions (bounce rate). Product
// views (TypeProductView) annotate a page, engagement (TypeEngagement) closes one, content impressions
// (TypeContentImpression) record what was seen, app installs and updates (TypeAppInstall, TypeAppUpdate) mark a
// launch, refunds (TypeRefund) correct an order, forms and media (TypeForm, TypeMedia) describe interactions on a
// page, exceptions (TypeException) report an error. Only app installs and updates (and an app's exception) open a
// visit and refunds are booked into their order's; the others join the live one and without one are stored with
// session_id 0, visitless (engagement is dropped instead; ingest.joinsOnly). The visits_mv view (ClickHouse 00035)
// and storage/clickhouse.visitsSelect repeat the list.
const PassiveTypesSQL = "('product_view', 'page_engagement', 'content_impression', 'app_install', 'app_update', 'refund', 'form', 'media', 'exception')" //nolint:gosec // G101 false positive: event type names, no credentials

// PropStatus is the pageview prop carrying the page's HTTP status ("404" for not-found pages, sent by
// adnek('notfound') / data-404 and Matomo's 404 title convention); the catalog dimension page_status reads it.
const PropStatus = "status"

// ValidTypes are the event types the collector accepts.
var ValidTypes = map[string]bool{TypePageview: true, TypeEvent: true, TypeOutlink: true, TypeDownload: true,
	TypeProductView: true, TypeCartUpdate: true, TypeOrder: true, TypeRefund: true,
	TypeSearch: true, TypeEngagement: true, TypeContentImpression: true, TypeContentInteraction: true,
	TypeAppInstall: true, TypeAppUpdate: true, TypeException: true, TypeHeatmap: true, TypeForm: true, TypeMedia: true}

// Item is one product of an ecommerce event: the viewed product, a cart line or an order line.
type Item struct {
	SKU      string  `json:"sku"`
	Name     string  `json:"name,omitempty"`
	Category string  `json:"category,omitempty"`
	Price    float64 `json:"price,omitempty"`
	Quantity uint32  `json:"quantity,omitempty"`
}

// Ecommerce is the ecommerce part of an event (product_view, cart_update, order, or a Matomo pageview with
// a product, a refund, a subscription event with an amount). Revenue is the order's grand total, the cart's total,
// the refunded amount (negative once ingest booked it) or a subscription's amount; Currency is always the site's.
//
// An amount sent in another currency: the collector sets OriginalCurrency and leaves the amounts in it (FXRate 0);
// ingest converts them to Currency with the rate of the event's day and sets OriginalRevenue and FXRate
// (Revenue = OriginalRevenue × FXRate, rounded to 4 decimals). FXRate stays 0 when no rate was found.
type Ecommerce struct {
	OrderID  string  `json:"oid,omitempty"`
	Revenue  float64 `json:"rev,omitempty"`
	Subtotal float64 `json:"sub,omitempty"`
	Tax      float64 `json:"tax,omitempty"`
	Shipping float64 `json:"ship,omitempty"`
	Discount float64 `json:"disc,omitempty"`
	Currency string  `json:"cur,omitempty"`
	Items    []Item  `json:"items,omitempty"`

	OriginalCurrency string  `json:"ocur,omitempty"`
	OriginalRevenue  float64 `json:"orev,omitempty"`
	FXRate           float64 `json:"fx,omitempty"`
}

// ItemKind returns the ecommerce_items kind of an event's items: "view", "cart", "order" or "" (no item rows).
func ItemKind(typ string) string {
	switch typ {
	case TypeProductView, TypePageview:
		return "view"
	case TypeCartUpdate:
		return "cart"
	case TypeOrder:
		return "order"
	}
	return ""
}

// Raw is what the collector publishes to the queue.
// Privacy invariant: IP is already anonymised (truncated); the raw client IP never leaves the collector.
type Raw struct {
	EventID   uuid.UUID         `json:"id"`
	OrgID     uint32            `json:"org"`
	SiteID    uint32            `json:"site"`
	Timestamp time.Time         `json:"ts"`
	Type      string            `json:"type"`
	Name      string            `json:"name,omitempty"`
	URL       string            `json:"url"`
	Referrer  string            `json:"ref,omitempty"`
	Title     string            `json:"title,omitempty"`
	Screen    string            `json:"screen,omitempty"`
	Language  string            `json:"lang,omitempty"`
	UserAgent string            `json:"ua,omitempty"`
	IP        string            `json:"ip,omitempty"` // anonymised only
	VisitorID uint64            `json:"vid"`
	Value     float64           `json:"value,omitempty"`
	Props     map[string]string `json:"props,omitempty"`
	Consent   bool              `json:"consent,omitempty"`
	// UserID is the pseudonymised user id (privacy.UserIDHash), never the raw one; "" without one.
	UserID string `json:"uid,omitempty"`
	// DurationMS is the engaged time of an engagement event.
	DurationMS uint32 `json:"dur,omitempty"`
	// Campaign and CampaignKeyword are the Matomo tracker's stored attribution campaign (_rcn, _rck); enrich
	// uses them only when the page URL carries no campaign parameter.
	Campaign        string `json:"rcn,omitempty"`
	CampaignKeyword string `json:"rck,omitempty"`
	// Ecommerce is set for ecommerce events only.
	Ecommerce *Ecommerce `json:"ec,omitempty"`
	// Hints are the browser's User-Agent Client Hints; like UserAgent they are only parsed by enrich, never stored.
	Hints *Hints `json:"ch,omitempty"`
	// App is the app context of an event from an app site; Stack the scrubbed stack trace of an exception (ingest
	// stores it in app_exception_stacks, not on the event row).
	App   *App   `json:"app,omitempty"`
	Stack string `json:"stack,omitempty"`
	// SDK is the tracker or SDK that sent the event, <name>/<version> (CleanSDK); "" when none or invalid.
	SDK string `json:"sdk,omitempty"`
	// Redelivered is set by the queue consumer (not on the wire) when the message was delivered before: an earlier
	// attempt may have written it already (ingest drops it then).
	Redelivered bool `json:"-"`
	// Heatmap is the payload of a heatmap event (TypeHeatmap); such an event carries no visitor, user or address.
	Heatmap *Heatmap `json:"hm,omitempty"`
	// ClientEID is set by the collector when EventID derives from a client event id (eid): a retry after the queue's
	// duplicate window brings the same id again, so ingest drops it when it is stored already, like a redelivery.
	ClientEID bool `json:"ceid,omitempty"`
	// AIAgent names the AI agent that loaded the page for a person, from the Signature-Agent header of a signed
	// agent (Web Bot Auth, collector): its host, e.g. chatgpt.com. The visit is kept and marked (Event.AIAgent).
	AIAgent string `json:"agent,omitempty"`
	// Bot is set on a bot request (Type TypeBotHit) only: ingest writes it to bot_hits, never to events.
	Bot *BotHit `json:"bot,omitempty"`
	// Recording is set on a session recording upload (Type TypeRecording, docs/tracking/recordings.md): ingest gives
	// it the visit and hands it to the recording store instead of writing an event row.
	Recording *RecordingChunk `json:"rec,omitempty"`
}

// TypeBotHit marks a queued bot request (Raw.Bot): a crawler, AI fetcher or script seen by the tracker or in a
// server log. It is no event type of the wire format (not in ValidTypes) and never reaches the events table.
const TypeBotHit = "bot_hit"

// Bot hit sources.
const (
	BotSourceTracker    = "tracker"    // the bot ran the tracker (JavaScript), seen by the collector
	BotSourceLog        = "log"        // a server access log (nginx, Apache) imported via /api/v1/ingest/logs
	BotSourceCloudFront = "cloudfront" // a CloudFront standard access log imported the same way
	BotSourceCloudflare = "cloudflare" // Cloudflare Logpush or a Cloudflare Worker (/api/v1/ingest/cloudflare)
)

// BotHit describes a bot request; its time, URL and id (the hit id) are the Raw's. No IP or user agent is kept.
type BotHit struct {
	Name     string `json:"name,omitempty"`   // product token, e.g. GPTBot (bots.Identify)
	Category string `json:"cat"`              // bots.Identify category: search, ai, ai_user, preview, monitor, automation, crawler, no_ua
	Status   uint16 `json:"status,omitempty"` // HTTP status of the response, 0 when unknown (tracker hits)
	Source   string `json:"src"`              // BotSource*
}

// BotRow is one row of the bot_hits table (ClickHouse 00023).
type BotRow struct {
	OrgID     uint32
	SiteID    uint32
	Timestamp time.Time
	HitID     uuid.UUID
	Bot       string
	Category  string
	Host      string
	Path      string
	Status    uint16
	Source    string
}

// TypeRecording marks a Raw that carries a session recording upload; it never becomes an event row and is not
// accepted by POST /api/event (not in ValidTypes).
const TypeRecording = "recording"

// RecordingChunk is one part of a session recording upload: gzip-compressed rrweb events of one tab, as the
// recorder (adnek-rec.js) sent them. An upload over the collector's body limit arrives in several parts; the player
// joins the parts of an upload and skips an upload with a part missing.
type RecordingChunk struct {
	ID    uuid.UUID `json:"id"`    // the recording (collector: derived from the visitor and the recorder's id)
	Seq   uint16    `json:"seq"`   // upload number within the recording, from 0
	Part  uint8     `json:"part"`  // part of the upload, 0..Parts-1
	Parts uint8     `json:"parts"` // parts of the upload
	Start int64     `json:"start"` // client time of the upload's first and last rrweb event, Unix ms
	End   int64     `json:"end"`
	Data  []byte    `json:"data"` // the part's bytes of the gzip stream; empty once stored in object storage

	// Set by ingest from the Raw and its visit.
	OrgID     uint32    `json:"-"`
	SiteID    uint32    `json:"-"`
	SessionID uint64    `json:"-"`
	VisitorID uint64    `json:"-"`
	TS        time.Time `json:"-"` // when the collector received it
	Path      string    `json:"-"` // page path of the upload (no query string)
	Bytes     uint32    `json:"-"` // len(Data) as received (kept when Data moves to object storage)
}

// RecordingObjectKey is the object storage key of a chunk.
func (c RecordingChunk) RecordingObjectKey() string {
	return fmt.Sprintf("recordings/%d/%d/%s/%d-%d", c.OrgID, c.SiteID, c.ID, c.Seq, c.Part)
}

// Hints are User-Agent Client Hints: the Sec-CH-UA* request headers, completed by the
// high-entropy values the tracker reads from navigator.userAgentData (Matomo's tracker sends the same as uadata).
// The JSON names are those of userAgentData.getHighEntropyValues, so its result decodes as is.
type Hints struct {
	Brands          []Brand `json:"brands,omitempty"`          // brand and major version, with GREASE entries
	FullVersionList []Brand `json:"fullVersionList,omitempty"` // brand and full version
	Platform        string  `json:"platform,omitempty"`        // Windows, macOS, Android, Chrome OS, Linux …
	PlatformVersion string  `json:"platformVersion,omitempty"` // Windows: 1-10 = Windows 10, 13+ = Windows 11
	Model           string  `json:"model,omitempty"`           // device model, Android only
}

// App is the app context an app SDK sends with every event (docs/tracking/mobile-apps.md); the JSON names are the
// wire names. enrich prefers its OS, OS version, device model and device type over the user agent.
type App struct {
	Version    string `json:"version,omitempty"`
	Build      string `json:"build,omitempty"`
	Platform   string `json:"platform,omitempty"` // ios, android, web, macos, windows, linux
	OS         string `json:"os,omitempty"`
	OSVersion  string `json:"os_version,omitempty"`
	Device     string `json:"device,omitempty"`      // device model
	DeviceType string `json:"device_type,omitempty"` // mobile, tablet, desktop, tv
	// NetworkType is the connection when the event happened: wifi, cellular, ethernet, other, offline (per event).
	NetworkType string `json:"network_type,omitempty"`
	SDK         string `json:"sdk,omitempty"` // e.g. flutter/0.1.1; the collector stores it as Raw.SDK
}

// Brand is one entry of a Client Hints brand list.
type Brand struct {
	Brand   string `json:"brand"`
	Version string `json:"version"`
}

// Event is an enriched event; it maps 1:1 to a row of the ClickHouse `events` table.
type Event struct {
	OrgID     uint32
	SiteID    uint32
	Timestamp time.Time
	EventID   uuid.UUID
	SessionID uint64
	VisitorID uint64
	UserID    string

	Type  string
	Name  string
	URL   string
	Path  string
	Host  string
	Title string

	Referrer     string
	ReferrerHost string
	Channel      string // direct|search|social|ai_assistant|campaign|email|other_websites

	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMTerm     string
	UTMContent  string

	// Channel, Referrer, ReferrerHost, UTM*, EntryPath and the geo and device fields below (except
	// AIAgent) are visit-level: the ingest worker sets them from the session's first event.
	EntryPath string // path of the visit's first event

	Country string // ISO 3166-1 alpha-2, "" if unknown
	Region  string
	City    string

	DeviceType     string // desktop|mobile|tablet|bot|other
	OS             string
	OSVersion      string
	DeviceModel    string // e.g. Pixel 8, SM-S918B; "" when unknown (ClickHouse 00008)
	Browser        string
	BrowserVersion string
	Screen         string
	Language       string
	AIAgent        string

	// App context (ClickHouse 00011): visit-level like the device fields; "" for websites.
	AppVersion string
	AppBuild   string
	Platform   string
	// NetworkType is the app's connection when the event happened (ClickHouse 00032): per event, not visit-level.
	NetworkType string
	// SDK is the tracker or SDK that sent the event, e.g. web/1.4.0 or flutter/0.1.1 (ClickHouse 00033): per event.
	SDK string

	Value      float64
	DurationMS uint32
	Props      map[string]string
	Consent    bool

	// Ecommerce is set for ecommerce events only: its totals go to the events row (revenue, order_id, currency,
	// revenue_*), its items to ecommerce_items.
	Ecommerce *Ecommerce

	// Stack is the stack trace of an exception: written to app_exception_stacks, not to the events row.
	Stack string
}
