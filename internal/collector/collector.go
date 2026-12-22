// Package collector implements the public tracking endpoints: POST /api/v1/ingest/events and POST /api/event (one
// handler, credentials in ingest.go) and the Matomo-compatible
// /matomo.php and /piwik.php (matomo.go). It validates events, drops opted-out and bot traffic, derives the cookieless visitor id,
// anonymises the IP and publishes event.Raw to the queue. It never touches a database per request.
package collector

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"golang.org/x/sync/singleflight"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Publisher hands accepted events to the queue.
type Publisher interface {
	Publish(ctx context.Context, ev event.Raw) error
}

// SaltSource returns the secret salt for a UTC day.
type SaltSource interface {
	DailySalt(ctx context.Context, day time.Time) ([]byte, error)
}

// SiteLookup resolves site ids in memory (e.g. *sites.Registry, which reloads on a miss, rate-limited; never for a
// site in the trash).
type SiteLookup interface {
	Lookup(ctx context.Context, id uint32) (sites.Site, bool)
	// TrashedSite returns a site in the trash (its ID and OrgID): its events are dropped (reason site_deleted), not
	// refused.
	TrashedSite(id uint32) (sites.Site, bool)
}

// trashed reports whether site id is in the trash.
func (c *Collector) trashed(id uint32) bool {
	_, ok := c.o.Sites.TrashedSite(id)
	return ok
}

// Options configures a Collector. Log and Now default to slog.Default and time.Now.
type Options struct {
	Sites          SiteLookup
	Salts          SaltSource
	Publisher      Publisher
	TrustedProxies []netip.Prefix
	Log            *slog.Logger
	Now            func() time.Time

	// Rate and Burst bound the events per client address (token bucket); Rate <= 0 disables the limit.
	Rate  float64
	Burst int

	// UserIDKey pseudonymises user ids (privacy.UserIDHash, ADNEK_SECRET_KEY); nil drops them.
	UserIDKey []byte

	// Credentials resolves publishable keys and ingest tokens (ingest.go); nil: every key is unknown and every
	// token is refused.
	Credentials Credentials
	// IngestRate and IngestBurst bound the events per ingest token (ADNEK_INGEST_RATE, _BURST); ExceptionRate and
	// ExceptionBurst the exception events per site, once for ingest token requests and once for all others
	// (ADNEK_EXCEPTION_RATE, _BURST). Rate <= 0 disables a limit.
	IngestRate     float64
	IngestBurst    int
	ExceptionRate  float64
	ExceptionBurst int
}

// Limits of the public wire format.
const (
	maxBody      = 64 << 10
	maxEvents    = 50
	maxURL       = 2048
	maxTitle     = 512
	maxName      = 200
	maxProps     = 30
	maxPropValue = 256
	maxLang      = 35
	maxUA        = 1024

	readTimeout    = 10 * time.Second
	publishTimeout = 5 * time.Second
	saltTimeout    = 3 * time.Second
	saltRetry      = time.Second // a failed salt load is retried after it (dailySalt)
)

var (
	propKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	screenRe  = regexp.MustCompile(`^[0-9]{1,5}x[0-9]{1,5}$`)
	vidRe     = regexp.MustCompile(`^[0-9a-f]{16}$`)

	eventsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "adnek_collector_events_total",
		Help: "Events received by the collector by source (adnek|matomo|recording) and result (accepted|invalid|dropped).",
	}, []string{"source", "result"})
	droppedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "adnek_collector_dropped_total",
		Help: "Events dropped by the collector by source (adnek|matomo|recording) and reason (bot|optout|dnt|ip|user_agent|host|tracking_host|no_key|key_origin|consent|exception_rate|rate|stale|unsupported|feature); user_id_no_key counts kept events whose user id was dropped (no ADNEK_SECRET_KEY).",
	}, []string{"source", "reason"})
)

// Metric sources: the native endpoint and the Matomo-compatible one.
const (
	srcAdnek  = "adnek"
	srcMatomo = "matomo"
)

// drop counts n dropped events.
func drop(src, reason string, n int) {
	eventsTotal.WithLabelValues(src, "dropped").Add(float64(n))
	droppedTotal.WithLabelValues(src, reason).Add(float64(n))
}

// Collector serves the tracking endpoint.
type Collector struct {
	o     Options
	rate  *rateLimiter // nil: no limit
	appIP *rateLimiter // per-address ceiling of app installs (allowRequest); nil: no limit
	keys  *rateLimiter // per-key ceiling of publishable keys (allowRequest); nil: no limit
	toks  *rateLimiter // per ingest token; nil: no limit
	exc   *rateLimiter // exception events per site without an ingest token (anonymous, publishable key); nil: no limit
	excT  *rateLimiter // exception events per site with an ingest token, so forged anonymous ones cannot crowd them out
	excIP *rateLimiter // exceptions per site and client address without a token: one source gets a share of exc
	recIP *rateLimiter // recording bytes per client address (recording.go)

	mu        sync.Mutex // guards salts and saltErr
	salts     map[time.Time][]byte
	saltErr   map[time.Time]saltFailure // the last failed load per date (dailySalt)
	saltLoads singleflight.Group
}

// saltFailure is a failed salt load and when it happened.
type saltFailure struct {
	at  time.Time
	err error
}

// New returns a Collector.
func New(o Options) *Collector {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Collector{o: o, rate: newRateLimiter("collector", o.Rate, o.Burst),
		appIP: newRateLimiter("collector-app", o.Rate*appIPFactor, o.Burst*appIPFactor),
		keys:  newRateLimiter("collector-key", o.Rate*appIPFactor, o.Burst*appIPFactor),
		toks:  newRateLimiter("collector-token", o.IngestRate, o.IngestBurst),
		exc:   newRateLimiter("collector-exception", o.ExceptionRate, o.ExceptionBurst),
		excT:  newRateLimiter("collector-exception-token", o.ExceptionRate, o.ExceptionBurst),
		excIP: newRateLimiter("collector-exception-ip", o.ExceptionRate/excIPShare, o.ExceptionBurst/excIPShare),
		recIP: newRateLimiter("collector-recording", recBytesRate, recBytesBurst)}
}

// Routes mounts the endpoints. Other methods get 405, also when the SPA is mounted at "/".
func (c *Collector) Routes(mux *http.ServeMux) {
	for path, h := range map[string]http.HandlerFunc{"/api/event": c.handleEvent, IngestPath: c.handleIngest} {
		mux.HandleFunc("POST "+path, h)
		mux.HandleFunc("OPTIONS "+path, handlePreflight)
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Allow", "POST, OPTIONS")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		})
	}
	mux.HandleFunc("POST /api/rec", c.handleRecording) // recording.go
	mux.HandleFunc("OPTIONS /api/rec", recPreflight)
	c.optOutRoutes(mux) // optout.go
	aliasRoutes(mux)    // aliases.go
	c.matomoRoutes(mux)
}

func setCORS(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type")
	h.Set("Access-Control-Max-Age", "86400")
	h.Set("Access-Control-Expose-Headers", "Date, Retry-After") // app SDKs in browsers (Flutter web): clock skew, 429 back-off
}

func handlePreflight(w http.ResponseWriter, _ *http.Request) {
	setCORS(w.Header())
	w.WriteHeader(http.StatusNoContent)
}

// payload is one event on the wire (event.WireEvent: its fields and their rules), plus what the collector derives.
// Tracking extensions: tracking.go; apps (ts, sent, eid, app, stack): apps.go; uadata: hints.go; ecommerce:
// ecommerce.go; credentials and visitor overrides: ingest.go.
type payload struct {
	event.WireEvent

	// HM is the heatmap part of a heatmap event (heatmaps.go).
	HM *hmPayload `json:"hm,omitempty"`

	ua       string           // user agent override (Matomo's ua parameter, an ingest token's ua); "" uses the request's
	rcn, rck string           // Matomo's stored attribution campaign name and keyword (_rcn, _rck)
	ec       *event.Ecommerce // validated ecommerce part (validateOne)

	token *sites.IngestToken // the request's ingest token (ingest.go); nil: key or anonymous
	v1    bool               // sent to /api/v1/ingest/events: overrides without a token are invalid
	key   *sites.Key         // the event's validated publishable key
	addr  netip.Addr         // an ingest token's ip override (raw: never leaves the collector)

	trashed bool // the site is in the trash (validateOne): dropped with reason site_deleted
}

// IngestPath is the versioned tracking endpoint (ingest.go); /api/event is the same handler without token support.
const IngestPath = "/api/v1/ingest/events"

func (c *Collector) handleEvent(w http.ResponseWriter, r *http.Request)  { c.serveEvents(w, r, false) }
func (c *Collector) handleIngest(w http.ResponseWriter, r *http.Request) { c.serveEvents(w, r, true) }

// serveEvents answers POST /api/event (v1 false) and POST /api/v1/ingest/events (v1 true; credentials: ingest.go).
func (c *Collector) serveEvents(w http.ResponseWriter, r *http.Request, v1 bool) {
	setCORS(w.Header())
	var tok *sites.IngestToken
	if v1 && r.Header.Get("Authorization") != "" {
		t, ok := c.ingestToken(r)
		if !ok {
			eventsTotal.WithLabelValues(srcAdnek, "invalid").Inc()
			w.Header().Set("WWW-Authenticate", `Bearer realm="adnek ingest"`)
			problem(w, http.StatusUnauthorized, "Unauthorized",
				"not an active ingest token: a service token (adks_…) with ingest:write on at least one site")
			return
		}
		tok = &t
	}
	// A token request comes from a backend: its own user agent, cookies and headers say nothing about the visitor
	// (the bot filter runs per event on a forwarded ua, publish).
	if tok == nil {
		if reason := earlyDrop(r, true); reason != "" { // optout.go
			drop(srcAdnek, dropMetric(reason), 1)
			c.recordEarly(w, r, reason) // drops.go
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	body, ok := readBody(w, r, srcAdnek)
	if !ok {
		return
	}
	ps, err := c.decodeValid(r.Context(), body, func(p *payload) {
		p.token, p.v1 = tok, v1
		if p.Key == "" {
			p.Key = r.URL.Query().Get("key") // a query key applies to every event, a body key overrides it
		}
	}) // batch.go
	if tok == nil {
		headerLang(ps, r) // hints.go: language from Accept-Language when the event has none
	}
	if err != nil {
		eventsTotal.WithLabelValues(srcAdnek, "invalid").Add(float64(max(len(ps), 1)))
		invalidPayload(w, err) // batch.go: lists every invalid event
		return
	}
	if c.publish(w, r, ps, srcAdnek) {
		w.WriteHeader(http.StatusAccepted)
	}
}

// readBody reads the request body within the public limits. On error it answers 413 or 400 and returns false.
func readBody(w http.ResponseWriter, r *http.Request, src string) ([]byte, bool) {
	// The server has no global read timeout; bound slow bodies on this public endpoint.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(readTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err == nil {
		return body, true
	}
	eventsTotal.WithLabelValues(src, "invalid").Inc()
	if errors.As(err, new(*http.MaxBytesError)) {
		problem(w, http.StatusRequestEntityTooLarge, "Payload too large", fmt.Sprintf("body exceeds %d bytes", maxBody))
		return nil, false
	}
	problem(w, http.StatusBadRequest, "Invalid payload", "could not read body")
	return nil, false
}

// publish applies the per-site exclusions to validated events and publishes the rest. It returns false after
// answering 503; on true the caller writes its success response (also when everything was excluded, so a
// client cannot tell excluded from accepted).
func (c *Collector) publish(w http.ResponseWriter, r *http.Request, ps []payload, src string) bool {
	ip := clientIP(r, c.o.TrustedProxies)
	if !c.allowRequest(r.Context(), ip, ps, c.o.Now()) { // ratelimit.go
		drop(src, "rate", len(ps))
		recordDrops(w, r, ps, "rate") // drops.go
		w.Header().Set("Retry-After", "1")
		problem(w, http.StatusTooManyRequests, "Too many events", "rate limit exceeded")
		return false
	}
	dnt := r.Header.Get("DNT") == "1" || r.Header.Get("Sec-GPC") == "1"
	now := c.o.Now().UTC()
	reqHost := auth.RequestHost(r, c.o.TrustedProxies)
	origin := r.Header.Get("Origin")
	kept := ps[:0]
	for _, p := range ps {
		site, _ := c.o.Sites.Lookup(r.Context(), p.Site) // existence checked in validate
		reason := ""
		switch {
		case p.trashed:
			reason = "site_deleted"
		case !p.inWindow(now): // queued by an app for longer than a day
			drop(src, "stale", 1)
			continue
		case p.token != nil: // a trusted backend: any page host, any tracking host; bot filter on the visitor's ua only
			if p.UA != "" {
				reason = botReason(p.UA)
			}
		case !hostAllowed(site, p.URL):
			reason = "host"
		case !viaTrackingHost(site, reqHost):
			reason = "tracking_host"
		case p.key == nil && !site.PrivacySettings().AcceptWithoutKey:
			reason = "no_key"
		case p.key != nil && !p.key.AllowsOrigin(origin):
			reason = "key_origin"
		}
		if reason == "" {
			reason = excluded(site.PrivacySettings(), p.clientAddr(ip), p.visitorUA(r), dnt || p.DNT)
		}
		if reason != "" {
			drop(src, dropMetric(reason), 1)
			recordDrop(w, r, p.Site, reason, 1)
			continue
		}
		switch site.PrivacySettings().ConsentMode { // docs/privacy-and-compliance.md
		case sites.ConsentRequired:
			if !p.Consent {
				drop(src, "consent", 1)
				recordDrop(w, r, p.Site, "consent", 1)
				continue
			}
		case sites.ConsentCookieless: // never a persistent id (nor anything that needs consent)
			p.Consent = false
		}
		// Per-site exception buckets: a loop on a large site or forged events cannot flood ClickHouse. Token requests
		// have their own, so forged anonymous exceptions cannot silence a backend's.
		// Without a token one client address first takes from its own share, so it cannot drain the site's bucket.
		exc, siteKey := c.exc, strconv.FormatUint(uint64(p.Site), 10)
		if p.token != nil {
			exc = c.excT
		}
		if p.Type == event.TypeException && ((p.token == nil && !c.excIP.take(siteKey+"|"+clientKey(ip), 1, now)) || !exc.take(siteKey, 1, now)) {
			drop(src, "exception_rate", 1)
			recordDrop(w, r, p.Site, "exception_rate", 1)
			continue
		}
		if p.Type == event.TypeHeatmap {
			if !site.HasFeature(sites.FeatureHeatmaps) { // a stale snippet: the feature is off
				drop(src, "feature", 1)
				continue
			}
			if sites.HeatmapsNeedConsent(site.PrivacySettings()) && !p.Consent {
				drop(src, "consent", 1)
				recordDrop(w, r, p.Site, "consent", 1)
				continue
			}
		}
		kept = append(kept, p)
	}
	ps = kept
	if len(ps) == 0 {
		return true
	}

	// Every salt before the first publish: a missing salt fails the request with nothing published.
	salts := make([][]byte, len(ps))
	for i, p := range ps {
		site, _ := c.o.Sites.Lookup(r.Context(), p.Site)
		salt, err := c.dailySalt(r.Context(), saltDay(site, now))
		if err != nil {
			c.o.Log.Error("daily salt unavailable", "err", err)
			problem(w, http.StatusServiceUnavailable, "Service unavailable", "try again later")
			return false
		}
		salts[i] = salt
	}
	// A request with several events is published event by event, so a failure in the middle answers 503 after the
	// first events were queued, and bulk clients (Matomo bulk tracking, import_logs.py) resend the whole request. Its
	// event ids are derived from the request, so JetStream drops the resent ones within its duplicate window.
	var reqKey []byte
	if len(ps) > 1 {
		reqKey = requestKey(salts[0], ip, r.UserAgent(), ps)
	}
	// Once validated, the events are accepted even if the client goes away (beacons on page unload),
	// so a disconnect cannot leave half a batch published.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishTimeout)
	defer cancel()
	// ponytail: sequential publish (one JetStream round-trip per event); use async publish
	// with a single ack wait if batch requests dominate latency.
	for i, p := range ps {
		site, _ := c.o.Sites.Lookup(r.Context(), p.Site) // existence checked in validate
		priv := site.PrivacySettings()
		ua := p.visitorUA(r)
		if len(ua) > maxUA {
			ua = ua[:maxUA]
		}
		salt, addr := salts[i], p.clientAddr(ip)
		vid := visitorID(salt, p.Site, addr, ua)
		if site.Identity != nil && site.Identity.Cookieless { // cross-site visitors: one cookieless id across the org's included sites
			vid = orgVisitorID(salt, site.Identity.OrgID, addr, ua)
		}
		if site.Kind == sites.KindApp && !p.Consent && vidRe.MatchString(p.VID) { // per-launch id, never stored raw
			vid = appVisitorID(salt, p.Site, p.VID)
		}
		if srv := p.serverSubject(); srv != "" { // a backend event of a subject without its visitor (ingest.go)
			vid = serverVisitorID(salt, p.Site, srv)
		}
		cookieless := vid // alias.go
		if p.Consent && vidRe.MatchString(p.VID) {
			vid, _ = strconv.ParseUint(p.VID, 16, 64)
		}
		at, _ := p.eventTime(now) // stale events were dropped above
		name, evIP := p.Name, ""
		if addr.IsValid() {
			evIP = anonymize(addr).String()
		}
		if p.Type == event.TypeOutlink || p.Type == event.TypeDownload || p.Type == event.TypeMedia {
			name = stripParams(name, priv)
		}
		if priv.StoreIPNone {
			evIP = "" // no geo either: the worker gets no address at all
		}
		raw := event.Raw{
			EventID: eventIDOf(reqKey, i, site.OrgID, p), OrgID: site.OrgID, SiteID: p.Site, Timestamp: at,
			Type: p.Type, Name: name, URL: stripParams(p.URL, priv), Referrer: stripParams(p.Ref, priv),
			Title: p.Title, Screen: p.Screen, Language: p.Lang, UserAgent: ua, IP: evIP, VisitorID: vid,
			Value: p.Value, Props: p.Props, Consent: p.Consent, Campaign: p.rcn, CampaignKeyword: p.rck, Ecommerce: p.ec,
		}
		_, raw.ClientEID = clientEventID(site.OrgID, p.Site, p.EID) // idempotency.go
		linked := priv.CrossDomain || (site.Identity != nil && site.Identity.Consented)
		raw.VisitorID = crossDomainVID(raw.VisitorID, p.URL, p.Consent, linked, now)
		raw.Props = stripProps(withSearch(p, site, priv), priv)
		raw.Props = withAlias(raw.Props, raw.VisitorID, cookieless, priv)
		raw.UserID = userID(c.o.UserIDKey, site, p.UID, p.Consent, priv)
		recordUserID(w, r, c.o.UserIDKey, p, priv, raw.UserID) // drops.go
		if len(c.o.UserIDKey) == 0 && strings.TrimSpace(p.UID) != "" && p.Consent && priv.UserIDEnabled {
			droppedTotal.WithLabelValues(src, "user_id_no_key").Inc() // the event is kept, only its user id is lost
		}
		raw.DurationMS = uint32(p.Engaged)
		raw.App, raw.Stack = p.App, p.Stack
		sdk := p.SDK
		if p.App != nil && p.App.SDK != "" { // app SDKs send it in the app context
			sdk = p.App.SDK
		}
		raw.SDK = event.CleanSDK(sdk) // a malformed value is dropped, the event kept
		hdr := r.Header
		if p.ua != "" || p.token != nil { // a ua override or a backend: the request's headers describe another client
			hdr = nil
		}
		raw.Hints = hints(p.UAData, hdr)
		if p.Type == event.TypeHeatmap {
			raw = heatmapRaw(raw, p)
		}
		if hdr != nil {
			raw.AIAgent = signedAgent(hdr.Get("Signature-Agent")) // bots.go: a signed AI agent browsing for a person
		}
		if err := c.o.Publisher.Publish(pctx, raw); err != nil {
			c.o.Log.Error("publish event failed", "site", p.Site, "err", err)
			problem(w, http.StatusServiceUnavailable, "Service unavailable", "try again later")
			return false
		}
		eventsTotal.WithLabelValues(src, "accepted").Inc()
		c.markUsed(p)
	}
	return true
}

// decode accepts a single object or an array of 1..maxEvents objects.
func decode(body []byte) ([]payload, error) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '[' {
		var raws []json.RawMessage // element by element, so a wrongly typed field names its event (batch.go)
		if err := json.Unmarshal(body, &raws); err != nil {
			return nil, fmt.Errorf("malformed JSON: %w", err)
		}
		if len(raws) == 0 || len(raws) > maxEvents {
			return make([]payload, len(raws)), fmt.Errorf("batch must contain 1 to %d events", maxEvents)
		}
		ps, errs := make([]payload, len(raws)), batchError{}
		for i, raw := range raws {
			if err := json.Unmarshal(raw, &ps[i]); err != nil {
				errs.add(i, len(raws), fmt.Errorf("malformed JSON: %w", err))
			}
		}
		return ps, errs.orNil()
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("malformed JSON: %w", err)
	}
	return []payload{p}, nil
}

func (c *Collector) validateOne(ctx context.Context, p *payload) error {
	site, ok := c.o.Sites.Lookup(ctx, p.Site)
	if !ok && c.trashed(p.Site) { // accepted and dropped in publish, like an excluded event
		p.trashed = true
		return nil
	}
	if !ok {
		return errors.New("unknown site")
	}
	if err := c.validateCred(ctx, site, p); err != nil { // ingest.go
		return err
	}
	if !event.ValidTypes[p.Type] {
		return fmt.Errorf("invalid type %q", p.Type)
	}
	ec, err := p.ecommerce(site)
	if err != nil {
		return err
	}
	p.ec = ec
	if err := validURL(site, p.URL); err != nil {
		return err
	}
	if len(p.Ref) > maxURL {
		return errors.New("ref too long")
	}
	if utf8.RuneCountInString(p.Title) > maxTitle {
		return errors.New("title too long")
	}
	switch p.Type {
	case event.TypeEvent, event.TypeForm, event.TypeMedia:
		if p.Name == "" || utf8.RuneCountInString(p.Name) > maxName {
			return fmt.Errorf("name is required for type %s (max %d characters)", p.Type, maxName)
		}
	case event.TypeOutlink, event.TypeDownload:
		if !isHTTPURL(p.Name) {
			return fmt.Errorf("name must be the target http(s) URL for type %s", p.Type)
		}
	case event.TypeException: // the exception type, checked and scrubbed in validateApp
	case event.TypeEngagement:
		if len(p.Name) > maxPageID { // the tracker's page id (tracking.go): reports of one pageview share it
			p.Name = ""
		}
	default:
		p.Name = ""
	}
	if len(p.Props) > maxProps {
		return fmt.Errorf("at most %d props", maxProps)
	}
	for k, v := range p.Props {
		if !propKeyRe.MatchString(k) {
			return fmt.Errorf("invalid prop key %q", k)
		}
		if utf8.RuneCountInString(v) > maxPropValue && (p.Type != event.TypeException || k != event.PropMessage) { // validateApp cuts it
			return fmt.Errorf("prop %q value too long", k)
		}
	}
	if p.Screen != "" && !screenRe.MatchString(p.Screen) {
		return errors.New("screen must look like 1920x1080")
	}
	if len(p.Lang) > maxLang {
		return errors.New("lang too long")
	}
	if err := validateExt(p); err != nil {
		return err
	}
	if err := validateHeatmap(p); err != nil {
		return err
	}
	return validateApp(site, p)
}

func isHTTPURL(s string) bool {
	if len(s) > maxURL {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// excluded returns why a site's privacy settings drop a request, or "".
func excluded(p sites.Privacy, ip netip.Addr, ua string, dnt bool) string {
	switch {
	case dnt && p.RespectDNT:
		return "dnt"
	case ip.IsValid() && p.ExcludesIP(ip):
		return "ip"
	case p.ExcludesUserAgent(ua):
		return "user_agent"
	}
	return ""
}

// stripParams: see strip.go. isBot, botReason: see bots.go.

// clientIP is the visitor's address (X-Forwarded-For only from trusted proxies); shared with the IAM rate limits.
var clientIP = auth.ClientIP

// anonymize keeps the /24 of IPv4 and the /48 of IPv6 addresses.
func anonymize(ip netip.Addr) netip.Addr {
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	p, _ := ip.WithZone("").Prefix(bits)
	return p.Addr()
}

// visitorID is the first 8 bytes of HMAC-SHA256(salt, siteID || 0 || ip || 0 || ua).
func visitorID(salt []byte, siteID uint32, ip netip.Addr, ua string) uint64 {
	m := hmac.New(sha256.New, salt)
	m.Write(binary.BigEndian.AppendUint32(nil, siteID))
	m.Write([]byte{0})
	m.Write(ip.AsSlice())
	m.Write([]byte{0})
	m.Write([]byte(ua))
	return binary.BigEndian.Uint64(m.Sum(nil))
}

// orgVisitorID is visitorID for a site included in its org's cross-site visitors with cookieless ids shared:
// HMAC-SHA256(salt, orgID || 3 || ip || 0 || ua). The 3 separator (0 for sites, 1 for the former site groups, 2 for
// app launches) keeps org inputs apart from the others, so an org never shares ids with a site of the same number.
func orgVisitorID(salt []byte, orgID uint32, ip netip.Addr, ua string) uint64 {
	m := hmac.New(sha256.New, salt)
	m.Write(binary.BigEndian.AppendUint32(nil, orgID))
	m.Write([]byte{3})
	m.Write(ip.AsSlice())
	m.Write([]byte{0})
	m.Write([]byte(ua))
	return binary.BigEndian.Uint64(m.Sum(nil))
}

// saltDay is the date whose salt makes a site's cookieless ids at now: the site's local date, so ids rotate at local
// midnight, where its daily reports cut anyway (a UTC rotation would split visits and count a visitor twice within
// one local day). Sites that share cookieless ids across the org use the shared zone (CrossSiteIdentity.Timezone), so all
// included sites rotate together. Returned as midnight UTC of that date (the key of the salt store).
func saltDay(site sites.Site, now time.Time) time.Time {
	tz := site.Timezone
	if site.Identity != nil && site.Identity.Cookieless {
		tz = site.Identity.Timezone
	}
	y, m, d := now.In(sites.Location(tz)).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// dailySalt returns the salt of a date, cached. Sites in different zones use up to three dates at once (UTC-12 to
// UTC+14); the cache keeps the dates within two days of the latest one requested. A missing date is loaded once for
// all requests that need it (singleflight) and outside the mutex, so a slow database at a date change stalls only
// the sites of that date; a failed load answers its error for saltRetry before the next try.
func (c *Collector) dailySalt(ctx context.Context, day time.Time) ([]byte, error) {
	c.mu.Lock()
	s, ok := c.salts[day]
	failed, err := c.saltErr[day].at, c.saltErr[day].err
	c.mu.Unlock()
	if ok {
		return s, nil
	}
	if err != nil && time.Since(failed) < saltRetry {
		return nil, err
	}
	v, err, _ := c.saltLoads.Do(day.Format(time.DateOnly), func() (any, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saltTimeout)
		defer cancel()
		s, err := c.o.Salts.DailySalt(sctx, day)
		if err == nil && len(s) == 0 {
			err = errors.New("empty salt")
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.salts == nil {
			c.salts, c.saltErr = map[time.Time][]byte{}, map[time.Time]saltFailure{}
		}
		if err != nil {
			err = fmt.Errorf("load daily salt: %w", err)
			c.saltErr[day] = saltFailure{time.Now(), err}
			return nil, err
		}
		for d := range c.salts {
			if d.Before(day.AddDate(0, 0, -2)) || d.After(day.AddDate(0, 0, 2)) {
				delete(c.salts, d)
			}
		}
		clear(c.saltErr)
		c.salts[day] = s
		return s, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

// requestKey identifies a request with several events (HMAC with the daily salt, so it cannot be linked to a client
// once the salt is deleted): the client address and user agent, and every event as validated.
func requestKey(salt []byte, ip netip.Addr, ua string, ps []payload) []byte {
	m := hmac.New(sha256.New, salt)
	m.Write(ip.AsSlice())
	m.Write([]byte{0})
	m.Write([]byte(ua))
	for _, p := range ps {
		p.Sent = 0              // set anew for every attempt: a resent request must keep its event ids
		b, _ := json.Marshal(p) // plain fields: cannot fail
		m.Write([]byte{0})
		m.Write(b)
		m.Write([]byte("\x00" + p.ua + "\x00" + p.rcn + "\x00" + p.rck))
	}
	return m.Sum(nil)
}

// eventID is a new UUIDv7, or with a request key the i-th event's id derived from it (the same for a resent request).
// ponytail: an identical bulk request sent again on purpose within the 30 s duplicate window is dropped too;
// Matomo's clients add a random value per request (r), which bulk payloads map away, so only exact resends match.
func eventID(reqKey []byte, i int) uuid.UUID {
	if reqKey == nil {
		return uuid.Must(uuid.NewV7())
	}
	return uuid.NewHash(sha256.New(), uuid.Nil, binary.BigEndian.AppendUint32(slices.Clone(reqKey), uint32(i)), 8) //nolint:gosec // G115: i is the index in one request batch (far below MaxUint32)
}

func problem(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}{title, detail})
}
