// Package benchdata generates deterministic, realistic synthetic visits for load tests and query
// benchmarks: 1-8 actions per visit, a Zipf page mix, realistic user agents, referrer/UTM mix,
// countries and several sites. The same seed always yields the same visits.
package benchdata

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/event"
)

// Site is a target site: its id and its domain (lowercase, without www.).
type Site struct {
	ID     uint32
	OrgID  uint32
	Domain string
}

// Action is one tracked action of a visit.
type Action struct {
	Type   string  // pageview|event|outlink|download
	Path   string  // page path the action happened on
	Title  string  // page title
	Name   string  // event name or outlink/download target URL
	Value  float64 // event value
	Props  map[string]string
	Offset time.Duration // time since the visit's first action
}

// Visit is one visit (session) of one visitor.
type Visit struct {
	Site     Site
	IP       netip.Addr // client IP (the collector sees it via X-Forwarded-For)
	UA       string
	Screen   string
	Lang     string
	Country  string // ISO code; only used by direct loads (the bench instance has no GeoIP)
	Referrer string // full referrer URL of the landing page, "" = direct
	UTM      string // query string of the landing page, e.g. "utm_source=newsletter&utm_medium=email"
	Actions  []Action
}

// URL returns the absolute URL of action i; the landing page carries the UTM query.
func (v *Visit) URL(i int) string {
	u := "https://" + v.Site.Domain + v.Actions[i].Path
	if i == 0 && v.UTM != "" {
		u += "?" + v.UTM
	}
	return u
}

// Ref returns the referrer the tracker would send for action i: the external referrer on the
// landing page, the previous page afterwards.
func (v *Visit) Ref(i int) string {
	if i == 0 {
		return v.Referrer
	}
	return v.URL(i - 1)
}

type choice[T any] struct {
	items []T
	cum   []float64
}

func newChoice[T any](items []T, weights []float64) choice[T] {
	if len(items) != len(weights) {
		panic("benchdata: items and weights differ in length")
	}
	c := choice[T]{items: items, cum: make([]float64, len(weights))}
	var sum float64
	for i, w := range weights {
		sum += w
		c.cum[i] = sum
	}
	for i := range c.cum {
		c.cum[i] /= sum
	}
	return c
}

func (c choice[T]) pick(r *rand.Rand) T {
	x := r.Float64()
	for i, v := range c.cum {
		if x < v {
			return c.items[i]
		}
	}
	return c.items[len(c.items)-1]
}

// UserAgents are realistic browser user agents (no bot markers), weighted roughly like 2026 web traffic.
var UserAgents = newChoice([]string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 17_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Linux; Android 14; SM-S921B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Linux; Android 14; SAMSUNG SM-A546B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/26.0 Chrome/122.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (iPad; CPU OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
}, []float64{24, 8, 5, 6, 5, 2, 1, 18, 3, 10, 6, 4, 5, 3})

// source is a traffic source: a referrer URL and/or a landing-page UTM query.
type source struct{ ref, utm string }

var sources = newChoice([]source{
	{"", ""}, // direct
	{"https://www.google.com/", ""},
	{"https://www.google.de/", ""},
	{"https://www.bing.com/", ""},
	{"https://duckduckgo.com/", ""},
	{"https://www.ecosia.org/", ""},
	{"https://www.facebook.com/", ""},
	{"https://t.co/abc123", ""},
	{"https://www.linkedin.com/feed/", ""},
	{"https://www.reddit.com/r/webdev/", ""},
	{"https://chatgpt.com/", ""},
	{"https://www.perplexity.ai/", ""},
	{"", "utm_source=chatgpt.com"},
	{"https://news.ycombinator.com/item?id=4242", ""},
	{"https://github.com/adnek-com/adnek", ""},
	{"https://blog.example.org/review", ""},
	{"", "utm_source=newsletter&utm_medium=email&utm_campaign=december"},
	{"https://www.google.com/", "utm_source=google&utm_medium=cpc&utm_campaign=winter_sale&utm_term=web+analytics"},
	{"https://www.facebook.com/", "utm_source=facebook&utm_medium=paid_social&utm_campaign=retargeting&utm_content=carousel"},
}, []float64{30, 18, 6, 4, 2, 1, 3, 2, 2, 2, 2, 1, 1, 2, 2, 3, 6, 6, 3})

var countries = newChoice(
	[]string{"DE", "US", "GB", "FR", "NL", "AT", "CH", "IT", "ES", "PL", "SE", "IN", "BR", "JP", "CA", ""},
	[]float64{28, 18, 8, 6, 5, 5, 4, 4, 4, 3, 2, 4, 3, 2, 2, 2})

var langs = newChoice([]string{"de-DE", "en-US", "en-GB", "fr-FR", "nl-NL", "es-ES", "it-IT"}, []float64{30, 35, 10, 7, 5, 7, 6})

var (
	desktopScreens = newChoice([]string{"1920x1080", "2560x1440", "1536x864", "1440x900", "3840x2160"}, []float64{40, 20, 15, 15, 10})
	mobileScreens  = newChoice([]string{"390x844", "393x852", "412x915", "360x800", "820x1180"}, []float64{30, 25, 20, 15, 10})
)

// actionCount: 1-8 actions, ~40 % single-action (bounced) visits.
var actionCount = newChoice([]int{1, 2, 3, 4, 5, 6, 7, 8}, []float64{40, 18, 13, 10, 7, 5, 4, 3})

var actionTypes = newChoice([]string{event.TypePageview, event.TypeEvent, event.TypeOutlink, event.TypeDownload}, []float64{78, 14, 5, 3})

var eventNames = newChoice([]string{"signup", "add_to_cart", "video_play", "newsletter_subscribe", "search", "cta_click"}, []float64{10, 25, 15, 10, 25, 15})

var outlinks = []string{"https://github.com/adnek-com/adnek", "https://twitter.com/adnek", "https://www.youtube.com/watch?v=abc", "https://docs.example.net/guide"}

var downloads = []string{"/files/whitepaper.pdf", "/files/pricing.pdf", "/downloads/adnek-setup.zip", "/files/report-2026.xlsx"}

// Pages is the per-site page catalogue: a few hot pages and a long tail, drawn with a Zipf law.
var Pages = func() []string {
	p := []string{"/", "/pricing", "/features", "/docs", "/docs/getting-started", "/blog", "/about", "/contact",
		"/docs/api", "/docs/tracker", "/docs/self-hosting", "/login", "/signup", "/careers", "/privacy", "/imprint"}
	for i := 1; len(p) < 400; i++ {
		switch i % 4 {
		case 0:
			p = append(p, fmt.Sprintf("/docs/guides/topic-%d", i))
		case 1, 2:
			p = append(p, fmt.Sprintf("/blog/post-%d", i))
		default:
			p = append(p, fmt.Sprintf("/products/item-%d", i))
		}
	}
	return p
}()

// Generator produces visits. Not safe for concurrent use; use one per goroutine (seed each differently).
type Generator struct {
	r     *rand.Rand
	zipf  *rand.Zipf
	sites choice[Site]
	pool  []visitor // recent visitors, reused for returning visits
	poolN int
}

type visitor struct {
	ip                    netip.Addr
	ua, screen, lang, cty string
}

// ReturnShare is the share of visits by a recently seen visitor (same IP and user agent).
const ReturnShare = 0.25

// New returns a generator. weights (optional, same length as sites) skews traffic across sites.
func New(seed uint64, sites []Site, weights []float64) *Generator {
	if len(sites) == 0 {
		panic("benchdata: no sites")
	}
	if weights == nil {
		weights = make([]float64, len(sites))
		for i := range weights {
			weights[i] = 1
		}
	}
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	return &Generator{
		r:     r,
		zipf:  rand.NewZipf(r, 1.15, 2, uint64(len(Pages)-1)),
		sites: newChoice(sites, weights),
		pool:  make([]visitor, 4096),
	}
}

func (g *Generator) newVisitor() visitor {
	ua := UserAgents.pick(g.r)
	screens := desktopScreens
	if isMobile(ua) {
		screens = mobileScreens
	}
	// Public-looking IPv4 (11.0.0.0-223.255.255.255); private ranges do not matter for the collector.
	ip := netip.AddrFrom4([4]byte{byte(11 + g.r.IntN(212)), byte(g.r.IntN(256)), byte(g.r.IntN(256)), byte(1 + g.r.IntN(254))})
	return visitor{ip: ip, ua: ua, screen: screens.pick(g.r), lang: langs.pick(g.r), cty: countries.pick(g.r)}
}

func isMobile(ua string) bool {
	for _, m := range []string{"iPhone", "iPad", "Android"} {
		if strings.Contains(ua, m) {
			return true
		}
	}
	return false
}

func (g *Generator) page() string { return Pages[g.zipf.Uint64()] }

// Visit returns the next visit.
func (g *Generator) Visit() Visit {
	var vis visitor
	if g.poolN > 0 && g.r.Float64() < ReturnShare {
		vis = g.pool[g.r.IntN(min(g.poolN, len(g.pool)))]
	} else {
		vis = g.newVisitor()
		g.pool[g.poolN%len(g.pool)] = vis
		g.poolN++
	}
	src := sources.pick(g.r)
	v := Visit{
		Site: g.sites.pick(g.r), IP: vis.ip, UA: vis.ua, Screen: vis.screen, Lang: vis.lang, Country: vis.cty,
		Referrer: src.ref, UTM: src.utm,
	}
	n := actionCount.pick(g.r)
	v.Actions = make([]Action, n)
	var off time.Duration
	path := g.page()
	for i := range v.Actions {
		typ := event.TypePageview
		if i > 0 {
			typ = actionTypes.pick(g.r)
			// Think time: 5 s - ~3 min between actions.
			off += time.Duration(5+g.r.ExpFloat64()*40) * time.Second
		}
		a := Action{Type: typ, Path: path, Offset: off}
		switch typ {
		case event.TypePageview:
			if i > 0 {
				path = g.page()
				a.Path = path
			}
		case event.TypeEvent:
			a.Name = eventNames.pick(g.r)
			if a.Name == "add_to_cart" {
				a.Value = float64(5 + g.r.IntN(200))
				a.Props = map[string]string{"plan": []string{"free", "pro", "business"}[g.r.IntN(3)]}
			}
		case event.TypeOutlink:
			a.Name = outlinks[g.r.IntN(len(outlinks))]
		case event.TypeDownload:
			a.Name = "https://" + v.Site.Domain + downloads[g.r.IntN(len(downloads))]
		}
		a.Title = title(a.Path)
		v.Actions[i] = a
	}
	return v
}

func title(path string) string {
	if path == "/" {
		return "Home"
	}
	return path[1:] + " | Example"
}

// Device is what the worker derives from a user agent.
type Device struct{ Type, OS, OSVersion, Browser, BrowserVersion string }

// Devices maps every generator user agent to the worker's own UA parsing (enrich), computed once,
// so direct loads carry exactly the values the ingest path would write.
func Devices() (map[string]Device, error) {
	e, err := enrich.New("")
	if err != nil {
		return nil, err
	}
	defer func() { _ = e.Close() }()
	m := map[string]Device{}
	for _, ua := range UserAgents.items {
		ev := e.Enrich(event.Raw{UserAgent: ua, URL: "https://example.com/"})
		m[ua] = Device{ev.DeviceType, ev.OS, ev.OSVersion, ev.Browser, ev.BrowserVersion}
	}
	return m, nil
}

// Events converts v into enriched rows as the ingest worker would write them for a visit starting at
// start: visit-level attribution (channel, referrer, UTM, entry_path) from the first action, one
// session id, event ids derived from the generator so loads are reproducible.
func (g *Generator) Events(v *Visit, start time.Time, visitorID uint64, dev map[string]Device, out []event.Event) []event.Event {
	q, _ := url.ParseQuery(v.UTM)
	refHost := ""
	if v.Referrer != "" {
		if u, err := url.Parse(v.Referrer); err == nil {
			refHost = strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		}
	}
	us, um, uc := q.Get("utm_source"), q.Get("utm_medium"), q.Get("utm_campaign")
	ch := enrich.Channel(refHost, v.Site.Domain, us, um, uc)
	d := dev[v.UA]
	sid := g.r.Uint64() | 1
	city := ""
	if v.Country == "DE" {
		city = []string{"Berlin", "Hamburg", "Munich", "Cologne", "Frankfurt am Main"}[g.r.IntN(5)]
	}
	for i := range v.Actions {
		a := &v.Actions[i]
		var id uuid.UUID
		binary.BigEndian.PutUint64(id[:8], g.r.Uint64())
		binary.BigEndian.PutUint64(id[8:], g.r.Uint64())
		id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80 // RFC 4122 version 4
		out = append(out, event.Event{
			OrgID: v.Site.OrgID, SiteID: v.Site.ID, Timestamp: start.Add(a.Offset), EventID: id,
			SessionID: sid, VisitorID: visitorID,
			Type: a.Type, Name: a.Name, URL: v.URL(i), Path: a.Path, Host: v.Site.Domain, Title: a.Title,
			Referrer: v.Referrer, ReferrerHost: refHost, Channel: ch,
			UTMSource: us, UTMMedium: um, UTMCampaign: uc, UTMTerm: q.Get("utm_term"), UTMContent: q.Get("utm_content"),
			EntryPath: v.Actions[0].Path,
			Country:   v.Country, City: city,
			DeviceType: d.Type, OS: d.OS, OSVersion: d.OSVersion, Browser: d.Browser, BrowserVersion: d.BrowserVersion,
			Screen: v.Screen, Language: v.Lang, Value: a.Value, Props: a.Props,
		})
	}
	return out
}

// VisitorID returns a stable visitor id for a visitor on a UTC day (cookieless ids rotate daily).
func VisitorID(v *Visit, day int) uint64 {
	h := uint64(14695981039346656037)
	for _, b := range v.IP.AsSlice() {
		h = (h ^ uint64(b)) * 1099511628211
	}
	for i := 0; i < len(v.UA); i++ {
		h = (h ^ uint64(v.UA[i])) * 1099511628211
	}
	h = (h ^ uint64(v.Site.ID)) * 1099511628211
	return (h ^ uint64(day)) * 1099511628211
}

// Hour draws an hour of day with a diurnal curve (night trough, peaks around 10-11 and 20-21 UTC).
func (g *Generator) Hour() int { return hours.pick(g.r) }

var hours = newChoice([]int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23},
	[]float64{2, 1.5, 1, 1, 1, 1.5, 2.5, 4, 5.5, 6.5, 7, 7, 6.5, 6.5, 6.5, 6, 6, 6, 6, 6.5, 7, 6.5, 4.5, 3})

// Intn exposes the generator's random source for callers that need reproducible extra draws.
func (g *Generator) Intn(n int) int { return g.r.IntN(n) }
