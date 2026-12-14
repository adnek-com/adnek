package event

import "regexp"

// WireEvent is one event of the public tracking endpoints POST /api/v1/ingest/events and POST /api/event
// (docs/tracking/server-side.md): a request body is one object or an array of 1 to 50. The collector decodes into it,
// and the OpenAPI schema of the ingest operation is generated from it, so the documented contract is the decoded one.
type WireEvent struct {
	_ struct{} `json:"-" additionalProperties:"true"` // unknown fields are ignored: additive fields must not break clients

	Site uint32 `json:"site" minimum:"1" doc:"Id of the website or app (site_id); it must exist."`
	Type string `json:"type" enum:"pageview,event,outlink,download,product_view,cart_update,order,refund,search,page_engagement,content_impression,content_interaction,app_install,app_update,exception,form,media,heatmap" doc:"Event type. heatmap carries the hm object of adnek-hm.js (docs/tracking/heatmaps.md) and needs the heatmaps feature."`
	URL  string `json:"url" maxLength:"2048" doc:"Page URL: absolute http(s), on app sites also app://<app id>/<screen>. Without an ingest token it must be on the site's domain, a subdomain or an allowed host. Exceptions lose query string and fragment."`

	Ref     string            `json:"ref,omitempty" maxLength:"2048" doc:"Referrer URL."`
	Title   string            `json:"title,omitempty" maxLength:"512" doc:"Page title."`
	Name    string            `json:"name,omitempty" doc:"event, form and media: the event, form or media name (1-200 characters); outlink and download: the target http(s) URL; exception: the exception type (1-200 characters); page_engagement: the page id. Ignored for other types."`
	Value   float64           `json:"value,omitempty" doc:"Numeric value of an event."`
	Props   map[string]string `json:"props,omitempty" doc:"Up to 30 properties, keys [A-Za-z0-9_.-]{1,64}, values up to 256 characters. search needs props.search, content types props.content_name; exception reads props.message and props.fatal."`
	Screen  string            `json:"screen,omitempty" pattern:"^[0-9]{1,5}x[0-9]{1,5}$" doc:"Screen size, e.g. 1920x1080."`
	Lang    string            `json:"lang,omitempty" maxLength:"35" doc:"Language tag, e.g. de-DE."`
	Consent bool              `json:"consent,omitempty" doc:"The visitor consented: vid is used as visitor id (consent mode optional), events without it are dropped in consent mode required."`
	VID     string            `json:"vid,omitempty" pattern:"^[0-9a-f]{16}$" doc:"Consented visitor id (16 lower-case hex characters); on app sites without consent the per-launch id."`
	UID     string            `json:"uid,omitempty" maxLength:"200" doc:"User id; kept pseudonymised only with consent on sites that keep user ids."`
	Engaged float64           `json:"engaged,omitempty" doc:"page_engagement: engaged time in milliseconds."`
	TS      int64             `json:"ts,omitempty" doc:"Event time (Unix milliseconds), at most 24 hours old; older events are dropped. Future times count as now."`
	Sent    int64             `json:"sent,omitempty" doc:"Client clock at send time (Unix milliseconds): corrects ts for a device clock that is off. Ignored with an ingest token."`
	EID     string            `json:"eid,omitempty" doc:"Client event id, a random UUID v4 kept per event: a retried event is stored once."`
	App     *App              `json:"app,omitempty" doc:"App context (app sites only)."`
	Stack   string            `json:"stack,omitempty" doc:"exception: the stack trace (cut at 16 KiB, scrubbed of e-mail and IP addresses, long digit runs and URL query strings)."`
	UAData  *Hints            `json:"uadata,omitempty" doc:"High-entropy User-Agent Client Hints (navigator.userAgentData)."`
	SDK     string            `json:"sdk,omitempty" doc:"Tracker or SDK that sent the event, <name>/<version> such as web/1.4.0: at most 32 characters, the name a-z, 0-9 and -, the version a digit, then letters, digits, ., + and -. App SDKs send it as app.sdk. Another value is left out; the event is kept."`

	OrderID  string  `json:"order_id,omitempty" doc:"order and refund: the order id."`
	Revenue  float64 `json:"revenue,omitempty" doc:"order: grand total; refund: refunded amount; cart_update: cart total."`
	Subtotal float64 `json:"subtotal,omitempty"`
	Tax      float64 `json:"tax,omitempty"`
	Shipping float64 `json:"shipping,omitempty"`
	Discount float64 `json:"discount,omitempty"`
	Currency string  `json:"currency,omitempty" pattern:"^[A-Z]{3}$" doc:"ISO 4217 code of the amounts; default the site currency."`
	Items    []Item  `json:"items,omitempty" doc:"Products of product_view, cart_update and order."`

	Release string `json:"release,omitempty" doc:"exception: release of the code that raised it, e.g. 2026.12.13+abc123 (other types ignore it; longer values are cut). Apps fall back to app.version."`
	Env     string `json:"env,omitempty" doc:"exception: environment such as production or staging (lower-cased, kept as 1-32 characters a-z, 0-9, _ or -, otherwise left out; other types ignore it)."`
	Route   string `json:"route,omitempty" doc:"exception, ingest token only: route template such as /users/:id (longer values are cut)."`
	Key     string `json:"key,omitempty" doc:"Publishable key (adkw_…) of the event's site; ?key= in the URL sets it for every event of the request."`

	// Visitor overrides: only with an ingest token (Authorization: Bearer adks_…).
	IP  string `json:"ip,omitempty" doc:"Ingest token only: the visitor's IP address (anonymised by the collector like a request address; visitor id, exclusions and location use it)."`
	UA  string `json:"ua,omitempty" doc:"Ingest token only: the visitor's user agent (bot filter, exclusions, visitor id, device)."`
	DNT bool   `json:"dnt,omitempty" doc:"Ingest token only: the visitor sent Do Not Track or Global Privacy Control."`
}

// sdkRe is the form of a stored SDK value: <name>/<version>, the version starting with a digit, e.g. flutter/0.1.1 or
// web/0.0.0-develop-abc1234.
var sdkRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}/[0-9][0-9A-Za-z.+-]*$`)

// maxSDK is the longest SDK value kept (Raw.SDK, Event.SDK, ClickHouse events.sdk).
const maxSDK = 32

// CleanSDK returns s when it is an SDK name and version in the stored form (sdkRe, at most 32 characters), else "":
// the value is a client's free text, so anything else is dropped rather than stored or shown.
func CleanSDK(s string) string {
	if len(s) > maxSDK || !sdkRe.MatchString(s) {
		return ""
	}
	return s
}
