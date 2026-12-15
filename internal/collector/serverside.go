package collector

// Server-side ingestion (docs/tracking/server-logs.md, docs/tracking/cloudflare.md): authenticated endpoints of the
// collector role that take server logs instead of tracker beacons.
//
//   - POST /api/v1/ingest/logs: an access log (nginx, Apache, CloudFront W3C; plain or gzip), e.g. from
//     `adnek import-logs`.
//   - POST /api/v1/ingest/cloudflare: Cloudflare HTTP request logs as NDJSON (plain or gzip), from a Logpush HTTP
//     destination or the documented Worker.
//
// Every line becomes a bot hit (bots.Identify, or the CDN's verified bot category) or, for people, a pageview with
// the log's own time: the 24 h limit of queued tracker events does not apply here, because the caller holds a token
// with ingest:write. Static assets and the site's API paths are skipped. Each line has a stable id (the request id,
// else a hash of the line), so importing a log again adds nothing: ingest drops pageviews it stored already
// (event.Raw.ClientEID) and bot_hits collapses equal hit ids. The raw IP of a line is used here only: hashed into the
// visitor id with a salt derived from today's daily salt and the line's day, and anonymised for the geo lookup.

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/bots"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Paths of the server-side ingestion.
const (
	PathIngestLogs       = "/api/v1/ingest/logs"
	PathIngestCloudflare = "/api/v1/ingest/cloudflare"
)

// Limits of one ingestion request. ponytail: one request is processed synchronously, line by line, with one queue
// round-trip per line; `adnek import-logs` sends large logs in chunks. Batch the publishes if imports get slow.
const (
	maxIngestBody    = 256 << 20 // compressed request body
	maxIngestBytes   = 2 << 30   // decompressed
	maxLogLine       = 64 << 10
	ingestDeadline   = 15 * time.Minute
	ingestMaxFuture  = 5 * time.Minute
	ingestSaltDomain = "adnek-server-logs"
)

// Authenticator authenticates a request's bearer token (*auth.Authenticator).
type Authenticator interface {
	Authenticate(r *http.Request, cookies bool) (authz.Principal, *iam.Session, error)
}

// OrgSites lists an org's websites and apps in memory (*sites.Registry).
type OrgSites interface {
	OrgSites(orgID uint32) []sites.Site
}

// ServerIngest serves the server-side ingestion endpoints next to the collector's (same queue, sites and salts).
type ServerIngest struct {
	C     *Collector
	Auth  Authenticator
	Sites OrgSites
}

// IngestResult is the answer of an ingestion request.
type IngestResult struct {
	Lines     int            `json:"lines"`
	Pageviews int            `json:"pageviews"`
	BotHits   int            `json:"bot_hits"`
	Skipped   map[string]int `json:"skipped"`
}

// Routes mounts the endpoints.
func (s ServerIngest) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+PathIngestLogs, func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, false) })
	mux.HandleFunc("POST "+PathIngestCloudflare, func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, true) })
}

// ingestSpace namespaces the ids of server log lines (a fixed random UUID).
var ingestSpace = uuid.MustParse("3b9e0f0e-6a7d-4c43-9f55-1d2b8c7e4a61")

// staticExt are file types that are never a page view nor worth a bot hit.
var staticExt = map[string]bool{".css": true, ".js": true, ".mjs": true, ".map": true, ".png": true, ".jpg": true,
	".jpeg": true, ".gif": true, ".svg": true, ".ico": true, ".webp": true, ".avif": true, ".bmp": true, ".woff": true,
	".woff2": true, ".ttf": true, ".otf": true, ".eot": true, ".mp4": true, ".webm": true, ".mp3": true, ".ogg": true,
	".wav": true, ".m4a": true, ".mov": true, ".zip": true, ".gz": true, ".tar": true, ".wasm": true}

// noPageExt are further file types that are fetched by bots (robots.txt, sitemaps, feeds) but are no page view.
var noPageExt = map[string]bool{".txt": true, ".xml": true, ".json": true, ".rss": true, ".atom": true,
	".webmanifest": true, ".pdf": true}

// noPagePrefixes are paths of APIs and the tracker itself, never a page view.
var noPagePrefixes = []string{"/api/", "/wp-json/", "/wp-admin/admin-ajax.php", "/_next/", "/matomo.php", "/piwik.php",
	"/adnek.js", "/adnek-ext.js", "/adnek-errors.js", "/a.js", "/a-ext.js", "/a-errors.js"}

func (s ServerIngest) serve(w http.ResponseWriter, r *http.Request, cloudflare bool) {
	p, _, err := s.Auth.Authenticate(r, false)
	var rl *iam.RateLimitError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(rl.RetryAfter.Seconds()))))
		problem(w, http.StatusTooManyRequests, "Too many requests", "too many invalid tokens from this address")
		return
	case errors.Is(err, auth.ErrNoCredential), errors.Is(err, iam.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", "Bearer")
		problem(w, http.StatusUnauthorized, "Unauthorized", "a token with the ingest:write scope is required (Authorization: Bearer …)")
		return
	case err != nil:
		s.C.o.Log.Error("ingest: authenticate", "err", err)
		problem(w, http.StatusInternalServerError, "Internal error", "try again later")
		return
	}
	q := r.URL.Query()
	targets, status, msg := s.targets(r, p, q.Get("site"))
	if status != 0 {
		problem(w, status, http.StatusText(status), msg)
		return
	}
	imp := &importer{c: s.C, targets: targets, now: s.C.o.Now().UTC(), pageviews: !cloudflare, scheme: "https",
		byHost: map[string]*sites.Site{}, salts: map[string][]byte{},
		res: IngestResult{Skipped: map[string]int{}}}
	if v := q.Get("pageviews"); v != "" {
		if imp.pageviews, err = strconv.ParseBool(v); err != nil {
			problem(w, http.StatusBadRequest, "Bad request", "pageviews must be true or false")
			return
		}
	}
	if v := q.Get("scheme"); v == "http" || v == "https" {
		imp.scheme = v
	}
	for _, e := range strings.Split(q.Get("exclude"), ",") {
		if e = strings.TrimSpace(e); strings.HasPrefix(e, "/") {
			imp.exclude = append(imp.exclude, e)
		}
	}
	parse := parseCloudflare
	if !cloudflare {
		lp, err := newLogParser(q.Get("format"))
		if err != nil {
			problem(w, http.StatusBadRequest, "Bad request", err.Error())
			return
		}
		parse = lp.parse
	}

	rc := http.NewResponseController(w) // big logs take longer than the server's read timeout
	_ = rc.SetReadDeadline(time.Now().Add(ingestDeadline))
	_ = rc.SetWriteDeadline(time.Now().Add(ingestDeadline + time.Minute))
	body, err := ingestBody(w, r)
	if err != nil {
		problem(w, http.StatusBadRequest, "Bad request", "body must be plain text or gzip")
		return
	}
	br := bufio.NewReaderSize(body, maxLogLine)
	for {
		line, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			imp.res.Lines++
			imp.res.Skipped["too_long"]++
			for errors.Is(err, bufio.ErrBufferFull) { // drop the rest of the line
				_, err = br.ReadSlice('\n')
			}
			if err == nil {
				continue
			}
		} else if len(line) > 0 {
			if perr := imp.line(r.Context(), string(line), parse); perr != nil {
				s.C.o.Log.Error("ingest: publish failed", "err", perr)
				problem(w, http.StatusServiceUnavailable, "Service unavailable",
					fmt.Sprintf("stopped after %d lines; send the log again (lines already stored are skipped)", imp.res.Lines))
				return
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if errors.As(err, new(*http.MaxBytesError)) {
				problem(w, http.StatusRequestEntityTooLarge, "Payload too large",
					fmt.Sprintf("stopped after %d lines; send at most %d MiB per request", imp.res.Lines, maxIngestBody>>20))
				return
			}
			problem(w, http.StatusBadRequest, "Bad request", fmt.Sprintf("reading the body failed after %d lines", imp.res.Lines))
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if n := imp.res.Skipped["site_deleted"]; n > 0 {
		recordDrop(w, r, targets[0].ID, "site_deleted", n)
		w.WriteHeader(http.StatusAccepted)
	}
	_ = json.NewEncoder(w).Encode(imp.res)
}

// targets returns the websites a request may ingest into: the site parameter, or every website of the token's org
// it holds ingest:write on. On failure it returns the HTTP status and message.
func (s ServerIngest) targets(r *http.Request, p authz.Principal, siteParam string) ([]sites.Site, int, string) {
	decide := func(site sites.Site) authz.Decision {
		return authz.Decide(p, authz.IngestWrite, authz.Site(site.OrgID, site.ID, false))
	}
	if siteParam != "" {
		id, err := strconv.ParseUint(siteParam, 10, 32)
		if err != nil {
			return nil, http.StatusBadRequest, "site must be a site id"
		}
		site, ok := s.C.o.Sites.Lookup(r.Context(), uint32(id))
		if !ok {
			if site, ok = s.C.o.Sites.TrashedSite(uint32(id)); !ok {
				return nil, http.StatusNotFound, "unknown site"
			}
		}
		switch d := decide(site); {
		case d.Outcome == authz.NotFound:
			return nil, http.StatusNotFound, "unknown site"
		case !d.Allowed():
			return nil, http.StatusForbidden, "the token needs the ingest:write scope on this site"
		case site.Trashed: // serve drops its lines (site_deleted)
		case site.Kind != sites.KindWebsite:
			return nil, http.StatusBadRequest, "server logs belong to a website, not an app or a group"
		}
		return []sites.Site{site}, 0, ""
	}
	if p.OrgID == 0 || s.Sites == nil {
		return nil, http.StatusBadRequest, "pass site=<id>"
	}
	var out []sites.Site
	for _, site := range s.Sites.OrgSites(p.OrgID) {
		if site.Kind == sites.KindWebsite && decide(site).Allowed() {
			out = append(out, site)
		}
	}
	if len(out) == 0 {
		return nil, http.StatusForbidden, "the token has ingest:write on no website"
	}
	return out, 0, ""
}

// ingestBody returns the request body, gunzipped when it is gzip (by magic bytes), within the size limits.
func ingestBody(w http.ResponseWriter, r *http.Request) (io.Reader, error) {
	br := bufio.NewReader(http.MaxBytesReader(w, r.Body, maxIngestBody))
	if magic, _ := br.Peek(2); bytes.Equal(magic, []byte{0x1f, 0x8b}) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		return http.MaxBytesReader(w, gz, maxIngestBytes), nil
	}
	return br, nil
}

// importer turns the lines of one request into bot hits and pageviews.
type importer struct {
	c         *Collector
	targets   []sites.Site
	now       time.Time
	pageviews bool // people's requests become pageviews (else only bot hits)
	scheme    string
	exclude   []string
	byHost    map[string]*sites.Site // nil value: no target
	salts     map[string][]byte      // per event day
	res       IngestResult
}

// line processes one log line. It returns an error only when publishing failed.
func (imp *importer) line(ctx context.Context, line string, parse func(string) (logRecord, int)) error {
	rec, res := parse(line)
	switch res {
	case recIgnore:
		return nil
	case recInvalid:
		imp.res.Lines++
		imp.res.Skipped["invalid"]++
		return nil
	}
	imp.res.Lines++
	skip := func(reason string) error { imp.res.Skipped[reason]++; return nil }
	if imp.targets[0].Trashed { // a website in the trash (then the only target): dropped like its events
		return skip("site_deleted")
	}
	site := imp.site(rec.host)
	if site == nil {
		return skip("unknown_host")
	}
	if !strings.HasPrefix(rec.uri, "/") || len(rec.uri) > maxURL {
		return skip("invalid")
	}
	if rec.at.After(imp.now.Add(ingestMaxFuture)) {
		return skip("future")
	}
	if cut := site.PrivacySettings().RetentionCutoff(imp.now, site.Location()); rec.at.Before(cut) {
		return skip("retention") // the retention job would delete it at once
	}
	pth, _, _ := strings.Cut(rec.uri, "?")
	ext := strings.ToLower(path.Ext(pth))
	if staticExt[ext] {
		return skip("static")
	}
	host := cmp.Or(rec.host, site.Domain)
	pageURL := cmp.Or(rec.scheme, imp.scheme) + "://" + host + rec.uri
	priv := site.PrivacySettings()
	id := imp.lineID(site, rec.key)

	name, cat := bots.Identify(rec.ua)
	if cat == "" && rec.botCat != "" {
		cat = rec.botCat
	}
	if cat != "" {
		raw := event.Raw{EventID: id, OrgID: site.OrgID, SiteID: site.ID, Timestamp: rec.at, Type: event.TypeBotHit,
			URL: stripParams(pageURL, priv),
			Bot: &event.BotHit{Name: name, Category: cat, Status: uint16(min(max(rec.status, 0), 999)), Source: cmp.Or(rec.source, event.BotSourceLog)}} //nolint:gosec // clamped to 0-999
		if err := imp.publish(ctx, raw); err != nil {
			return err
		}
		imp.res.BotHits++
		return nil
	}

	switch {
	case !imp.pageviews:
		return skip("people")
	case noPageExt[ext] || imp.noPage(pth):
		return skip("static")
	case rec.method != "" && rec.method != http.MethodGet:
		return skip("not_pageview")
	case rec.status != 0 && (rec.status < 200 || rec.status > 299) && rec.status != http.StatusNotModified:
		return skip("not_pageview")
	case excluded(priv, rec.ip, rec.ua, false) != "":
		return skip("excluded")
	case priv.ConsentMode == sites.ConsentRequired: // a log carries no consent
		return skip("consent")
	}
	salt, err := imp.salt(ctx, *site, rec.at)
	if err != nil {
		return err
	}
	ua := rec.ua
	if len(ua) > maxUA {
		ua = ua[:maxUA]
	}
	vid := visitorID(salt, site.ID, rec.ip, ua)
	if site.Identity != nil && site.Identity.Cookieless {
		vid = orgVisitorID(salt, site.Identity.OrgID, rec.ip, ua)
	}
	anonIP := ""
	if rec.ip.IsValid() && !priv.StoreIPNone {
		anonIP = anonymize(rec.ip).String()
	}
	ref := rec.referer
	if len(ref) > maxURL {
		ref = ""
	}
	raw := event.Raw{EventID: id, OrgID: site.OrgID, SiteID: site.ID, Timestamp: rec.at, Type: event.TypePageview,
		URL: stripParams(pageURL, priv), Referrer: stripParams(ref, priv), UserAgent: ua, IP: anonIP, VisitorID: vid,
		ClientEID: true, AIAgent: signedAgent(rec.agent)}
	raw.Props = stripProps(withSearch(payload{WireEvent: event.WireEvent{Type: event.TypePageview, URL: pageURL}}, *site, priv), priv)
	if err := imp.publish(ctx, raw); err != nil {
		return err
	}
	imp.res.Pageviews++
	return nil
}

func (imp *importer) publish(ctx context.Context, raw event.Raw) error {
	pctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	return imp.c.o.Publisher.Publish(pctx, raw)
}

// noPage reports whether a path is an API or tracker path, or one the request excludes.
func (imp *importer) noPage(p string) bool {
	for _, list := range [][]string{noPagePrefixes, imp.exclude} {
		for _, pre := range list {
			if strings.HasPrefix(p, pre) {
				return true
			}
		}
	}
	return false
}

// site returns the target website of a host: the only target when the log names no host (or the host is on it),
// else the target whose domain is the host, else one whose domain or allowed hosts cover it; nil when none does.
func (imp *importer) site(host string) *sites.Site {
	if s, ok := imp.byHost[host]; ok {
		return s
	}
	var found *sites.Site
	switch {
	case host == "" && len(imp.targets) == 1:
		found = &imp.targets[0]
	case host != "":
		for i, t := range imp.targets {
			if host == t.Domain || host == "www."+t.Domain {
				found = &imp.targets[i]
				break
			}
			if found == nil && t.PrivacySettings().AllowsHost(t.Domain, host) {
				found = &imp.targets[i]
			}
		}
	}
	imp.byHost[host] = found
	return found
}

// lineID is the event (or hit) id of a log line: a name-based UUID over org, site and the line's key.
func (imp *importer) lineID(site *sites.Site, key string) uuid.UUID {
	name := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, site.OrgID), site.ID)
	return uuid.NewHash(sha256.New(), ingestSpace, append(name, key...), 8)
}

// salt is the visitor id salt of a line: HMAC(today's daily salt, line's local day). Like the tracker's cookieless
// ids, a visitor gets a new id every day; the ids of one day agree across the requests of one upload day, and once
// today's salt is deleted (two days) they cannot be recomputed from the log.
func (imp *importer) salt(ctx context.Context, site sites.Site, at time.Time) ([]byte, error) {
	tz := site.Timezone
	if site.Identity != nil && site.Identity.Cookieless {
		tz = site.Identity.Timezone
	}
	day := tz + "|" + at.In(sites.Location(tz)).Format(time.DateOnly)
	if s, ok := imp.salts[day]; ok {
		return s, nil
	}
	y, m, d := imp.now.Date()
	base, err := imp.c.dailySalt(ctx, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, base)
	h.Write([]byte(ingestSaltDomain + "\x00" + day))
	s := h.Sum(nil)
	imp.salts[day] = s
	return s, nil
}
