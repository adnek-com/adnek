package collector

// Credentials of the tracking endpoints (docs/tracking/server-side.md). POST /api/v1/ingest/events and POST /api/event
// share one handler; in this order an event is sent with
//   - an ingest token (Authorization: Bearer adks_…, a service token with ingest:write; /api/v1/ingest/events only):
//     trusted backends, no host check, visitor overrides ip/ua/dnt and route, ts without sent correction, rate
//     limited per token;
//   - a publishable key (adkw_…: the event's key field, else ?key= of the request URL, on both paths): one site,
//     optional allowed origins, rate limited per key and client address under a per-key ceiling;
//   - nothing (anonymous): as /api/event always was, unless the site turned "accept events without a key" off.
// Both credentials are checked against the site registry in memory (sites.Registry), never the database.
// The raw visitor IP of an ip override is handled like a request address: anonymised before publishing, never
// logged or echoed.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Credentials resolves ingest credentials by the hex SHA-256 of their plaintext (*sites.Registry) and records
// their use (last_used_at, stored at the next registry refresh).
type Credentials interface {
	Key(ctx context.Context, hash string) (sites.Key, bool)
	IngestToken(ctx context.Context, hash string) (sites.IngestToken, bool)
	MarkUsed(id int64, token bool)
}

// Limits of the exception fields (internal/event PropRelease, PropEnv, PropRoute).
const (
	maxRelease = 64
	maxRoute   = 200
)

var envRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// errOverride is the 400 for visitor overrides without an ingest token on the versioned endpoint.
var errOverride = errors.New("ip, ua, dnt and route need an ingest token (Authorization: Bearer adks_…)")

// errServerProp is the 400 for server properties (srv_*) without an ingest token on the versioned endpoint.
var errServerProp = errors.New("props starting with " + iam.TrustedDimensionPrefix + " need an ingest token (Authorization: Bearer adks_…)")

// ingestToken resolves the request's bearer token. ok is false for anything but an active service token with
// ingest:write on at least one site (malformed, unknown, revoked, expired, without ingest:write, or a key).
func (c *Collector) ingestToken(r *http.Request) (sites.IngestToken, bool) {
	tok, ok := auth.BearerToken(r)
	if !ok || c.o.Credentials == nil {
		return sites.IngestToken{}, false
	}
	if prefix, ok := iam.ParseToken(tok); !ok || (prefix != iam.PrefixService && prefix != iam.PrefixLegacy) {
		return sites.IngestToken{}, false // rejected without a registry reload
	}
	return c.o.Credentials.IngestToken(r.Context(), iam.HashToken(tok))
}

// siteKey resolves a publishable key; malformed ones fail without a registry reload.
func (c *Collector) siteKey(ctx context.Context, plaintext string) (sites.Key, bool) {
	if c.o.Credentials == nil {
		return sites.Key{}, false
	}
	if prefix, ok := iam.ParseToken(plaintext); !ok || prefix != iam.PrefixPublishable {
		return sites.Key{}, false
	}
	return c.o.Credentials.Key(ctx, iam.HashToken(plaintext))
}

// validateCred applies the request's credential to an event of site: an ingest token must cover the site and enables
// the visitor overrides; a key must be active and belong to the site. Overrides without a token are a 400 on the
// versioned endpoint and ignored on /api/event, which always ignored unknown fields.
func (c *Collector) validateCred(ctx context.Context, site sites.Site, p *payload) error {
	if p.token != nil {
		if !p.token.Covers(site.ID) {
			return errors.New("site is not covered by the ingest token (ingest:write)")
		}
		if p.IP != "" {
			a, err := netip.ParseAddr(strings.TrimSpace(p.IP))
			if err != nil {
				return errors.New("ip must be an IPv4 or IPv6 address") // never echo it
			}
			p.addr = a.Unmap().WithZone("")
		}
		p.ua, p.Key = p.UA, ""
		return nil
	}
	if p.IP != "" || p.UA != "" || p.DNT || p.Route != "" {
		if p.v1 {
			return errOverride
		}
		p.IP, p.UA, p.DNT, p.Route = "", "", false, ""
	}
	// Server properties (srv_*) are trusted: embed profiles filter on them (iam.TrustedDimension), so a browser, an app
	// or a Matomo tracker can never set one.
	for k := range p.Props {
		if strings.HasPrefix(k, iam.TrustedDimensionPrefix) {
			if p.v1 {
				return errServerProp
			}
			delete(p.Props, k)
		}
	}
	if p.Key == "" {
		return nil
	}
	k, ok := c.siteKey(ctx, p.Key)
	switch {
	case !ok:
		return errors.New("unknown or revoked key")
	case k.SiteID != site.ID:
		return errors.New("key belongs to another site")
	}
	p.key = &k
	return nil
}

// visitorUA is the event's visitor user agent: an override (Matomo's ua, an ingest token's ua), else the request's. A
// token request without ua has none: the backend's own client says nothing about the visitor (visitor id from the
// address only, no device or browser).
func (p payload) visitorUA(r *http.Request) string {
	if p.ua != "" || p.token != nil {
		return p.ua
	}
	return r.UserAgent()
}

// serverSubject is what identifies the visitor of an ingest token event that carries srv_ properties but no visitor
// (not both ip and ua): its srv_ properties, sorted; "" for every other event. Without it the backend's own address
// would give the events of all subjects one visitor and, within the visit gap, one visit, and an embed row filter
// (iam.TrustedDimension) drops visits shared by two subjects (semantic mixedVisits). A consent id still wins.
func (p payload) serverSubject() string {
	if p.token == nil || p.addr.IsValid() && p.ua != "" {
		return ""
	}
	var kv []string
	for k, v := range p.Props {
		if strings.HasPrefix(k, iam.TrustedDimensionPrefix) {
			kv = append(kv, k+"="+v)
		}
	}
	slices.Sort(kv)
	return strings.Join(kv, "\x00")
}

// serverVisitorID is the visitor id of a backend event of serverSubject srv: HMAC-SHA256(salt, siteID || 4 || srv),
// rotating daily like every cookieless id (the 4 separator keeps the input apart from visitorID's, orgVisitorID's and
// appVisitorID's).
func serverVisitorID(salt []byte, siteID uint32, srv string) uint64 {
	m := hmac.New(sha256.New, salt)
	m.Write(binary.BigEndian.AppendUint32(nil, siteID))
	m.Write([]byte{4})
	m.Write([]byte(srv))
	return binary.BigEndian.Uint64(m.Sum(nil))
}

// clientAddr is the event's visitor address: an ingest token's ip override, else the request's.
func (p payload) clientAddr(req netip.Addr) netip.Addr {
	if p.addr.IsValid() {
		return p.addr
	}
	return req
}

// exceptionFields moves the top-level release, env and route of an exception into its props and sets its source
// (contract: token → server, app site → app, else browser; never the client's). Clients cannot set these props, nor
// grouping (ingest's), directly. Other types drop the fields.
func exceptionFields(site sites.Site, p *payload, props map[string]string) {
	for _, k := range []string{event.PropSource, event.PropRelease, event.PropEnv, event.PropRoute, event.PropGrouping} {
		delete(props, k)
	}
	switch {
	case p.token != nil:
		props[event.PropSource] = "server"
	case site.Kind == sites.KindApp:
		props[event.PropSource] = "app"
	default:
		props[event.PropSource] = "browser"
	}
	// A bad release, env or route never costs the error itself (browser beacons never see a 400): release and route
	// are cut, an env that is no lower-case token is left out.
	rel := strings.TrimSpace(stripInvisible(p.Release, false))
	if rel == "" && p.App != nil {
		rel = p.App.Version // validated and cleaned in validateApp
	}
	if rel = clip.Runes(rel, maxRelease); rel != "" {
		props[event.PropRelease] = rel
	}
	if env := strings.ToLower(strings.TrimSpace(p.Env)); envRe.MatchString(env) {
		props[event.PropEnv] = env
	}
	if route := clip.Runes(strings.TrimSpace(scrub(stripURLQueries(stripInvisible(p.Route, false)))), maxRoute); route != "" {
		props[event.PropRoute] = route
	}
}

// urlRe finds URLs in free text (stack frames, messages, routes): http(s) and scheme-relative ones anywhere, and
// absolute paths that carry a query or fragment after a space, quote, bracket, =, @ or comma (or at the start).
// lineCol is a frame's trailing :line[:column].
var (
	urlRe = regexp.MustCompile("(?i)(?:https?:)?//[^\\s\"'<>()\\[\\]{}`]+" +
		"|(?:^|[\\s\"'(\\[<=@,`])/[^\\s\"'<>()\\[\\]{}`?#]*[?#][^\\s\"'<>()\\[\\]{}`]*")
	lineCol = regexp.MustCompile(`(:\d+){1,2}$`)
)

// stripURLQueries removes query strings and fragments from every URL in s (exception texts, §9: they carry tokens,
// e-mail addresses and search terms): "GET /api/users?email=a@b.c 500" becomes "GET /api/users 500". A stack frame's
// trailing :line:column survives, so "at f (https://x.example/app.js?v=3:10:5)" becomes
// "at f (https://x.example/app.js:10:5)".
func stripURLQueries(s string) string {
	return urlRe.ReplaceAllStringFunc(s, func(u string) string {
		i := strings.IndexAny(u, "?#") // the leading boundary of a path is never ? or #
		if i < 0 {
			return u
		}
		tail := lineCol.FindString(u[i:])
		if last := u[len(u)-1:]; tail == "" && strings.ContainsAny(last, ",.;") { // prose punctuation after the URL
			tail = last
		}
		return u[:i] + tail
	})
}

// cutQuery removes query string and fragment from a page URL (exception events).
func cutQuery(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i]
	}
	return u
}

// eventTime is the event's time (eventTime): an ingest token's ts is the backend's own clock, so sent does not
// correct it.
func (p payload) eventTime(now time.Time) (time.Time, bool) {
	sent := p.Sent
	if p.token != nil {
		sent = 0
	}
	return eventTime(p.TS, sent, now)
}

// inWindow reports whether the event's time lies within the accepted window (older ones are dropped as stale).
func (p payload) inWindow(now time.Time) bool {
	_, ok := p.eventTime(now)
	return ok
}

// markUsed records the use of the event's key or token (last_used_at, ingest.go).
func (c *Collector) markUsed(p payload) {
	switch {
	case c.o.Credentials == nil:
	case p.token != nil:
		c.o.Credentials.MarkUsed(p.token.ID, true)
	case p.key != nil:
		c.o.Credentials.MarkUsed(p.key.ID, false)
	}
}
