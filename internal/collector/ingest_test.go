package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// Test credentials of the golden fixtures (testdata/ingest): generated for the tests, valid nowhere else.
const (
	testToken        = "adks_50biN13DnTXTWWgg11QsjASUkmc5GyzRAlxneR34PNw4cQC74" // ingest:write on sites 1, 2, 4, 5
	testTokenRevoked = "adks_AUcNebnzS10ErNkaTMZuLswUQewzusHD1RjpFmFXADO3lVWNX"
	testKey5         = "adkw_NjFr8Up84AsZRN3IpyJlQt2OcdVH4V7CWamfpzXKPWl1IwBKY" // site 5, any origin
	testKey5Origin   = "adkw_RuvRLMjhcmxnMBDRxlHozrwojfBalQSXBecccHP8Zmg30ZNk8" // site 5, https://locked.example only
	testKey1         = "adkw_k2N9F7moE8Uo1Dia9UucHXV3EgiZRZMHwYacjbGVVeC0ujO4a" // site 1
	testKeyRevoked   = "adkw_cIntKiIfg934OJAPoWMMm4y49KBi9Xb7jQmWKHFobTN2r4U5m"
)

type fakeCreds struct {
	mu   sync.Mutex
	keys map[string]sites.Key
	toks map[string]sites.IngestToken
	used map[[2]int64]int
}

func (f *fakeCreds) Key(_ context.Context, hash string) (sites.Key, bool) {
	k, ok := f.keys[hash]
	return k, ok
}

func (f *fakeCreds) IngestToken(_ context.Context, hash string) (sites.IngestToken, bool) {
	t, ok := f.toks[hash]
	return t, ok
}

func (f *fakeCreds) MarkUsed(id int64, token bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := int64(0)
	if token {
		k = 1
	}
	f.used[[2]int64{k, id}]++
}

// newIngestHarness has the sites of newHarness (site 1 with heatmaps) plus an app (4) and a site that accepts events only with a key or
// token (5), the test credentials, and the given options on top.
func newIngestHarness(t *testing.T, opt func(*Options)) (*harness, *fakeCreds) {
	t.Helper()
	locked := sites.DefaultPrivacy()
	locked.AcceptWithoutKey = false
	creds := &fakeCreds{used: map[[2]int64]int{},
		keys: map[string]sites.Key{
			iam.HashToken(testKey5):       {ID: 21, OrgID: 9, SiteID: 5},
			iam.HashToken(testKey5Origin): {ID: 22, OrgID: 9, SiteID: 5, AllowedOrigins: []string{"https://locked.example"}},
			iam.HashToken(testKey1):       {ID: 23, OrgID: 9, SiteID: 1},
		},
		toks: map[string]sites.IngestToken{iam.HashToken(testToken): {ID: 7, OrgID: 9, Sites: []uint32{1, 2, 4, 5}}},
	}
	h := &harness{mux: http.NewServeMux(), pub: &fakePub{}, salts: &fakeSalts{},
		now: time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)}
	o := Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "shop.de", Privacy: &harnessPrivacy, Features: "heatmaps"}, 2: {ID: 2, OrgID: 9},
			3: {ID: 3, OrgID: 9, Domain: "www.example.org", TrackingHost: "analytics.example.org", TrackingHostStrict: true, TrackingHostVerified: true},
			4: {ID: 4, OrgID: 9, Domain: "com.example.shop", Kind: sites.KindApp},
			5: {ID: 5, OrgID: 9, Domain: "locked.example", Privacy: &locked}},
		Salts: h.salts, Publisher: h.pub, Credentials: creds,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:            func() time.Time { return h.now },
	}
	if opt != nil {
		opt(&o)
	}
	New(o).Routes(h.mux)
	return h, creds
}

// fixture is one golden case of testdata/ingest: a request, the expected status, response members and headers, and
// the published events (each a subset of event.Raw's JSON; the count must match).
type fixture struct {
	Description     string            `json:"description"`
	Path            string            `json:"path"`
	Query           string            `json:"query"`
	Headers         map[string]string `json:"headers"`
	Body            json.RawMessage   `json:"body"`
	Status          int               `json:"status"`
	Response        map[string]any    `json:"response"`
	ResponseHeaders map[string]string `json:"response_headers"`
	Events          []map[string]any  `json:"events"`
}

func TestIngestFixtures(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "ingest", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	types := map[string]bool{}
	for _, f := range files {
		t.Run(strings.TrimSuffix(filepath.Base(f), ".json"), func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx fixture
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			h, _ := newIngestHarness(t, nil)
			target := fx.Path
			if fx.Query != "" {
				target += "?" + fx.Query
			}
			req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(fx.Body))
			req.RemoteAddr = "198.51.100.23:5555"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", chromeUA)
			for k, v := range fx.Headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.mux.ServeHTTP(rec, req)
			if rec.Code != fx.Status {
				t.Fatalf("status %d, want %d: %s", rec.Code, fx.Status, rec.Body)
			}
			if len(fx.Response) > 0 {
				var got map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("response %q: %v", rec.Body, err)
				}
				for k, want := range fx.Response {
					if !reflect.DeepEqual(got[k], want) {
						t.Errorf("response %s = %v, want %v", k, got[k], want)
					}
				}
			}
			for k, want := range fx.ResponseHeaders {
				if got := rec.Header().Get(k); got != want {
					t.Errorf("header %s = %q, want %q", k, got, want)
				}
			}
			if len(h.pub.evs) != len(fx.Events) {
				t.Fatalf("published %d events, want %d", len(h.pub.evs), len(fx.Events))
			}
			for i, want := range fx.Events {
				raw, _ := json.Marshal(h.pub.evs[i])
				var got map[string]any
				_ = json.Unmarshal(raw, &got)
				for k, w := range want {
					if !reflect.DeepEqual(got[k], w) {
						t.Errorf("event %d: %s = %v, want %v", i, k, got[k], w)
					}
				}
				types[h.pub.evs[i].Type] = true
			}
		})
	}
	for typ := range event.ValidTypes {
		if !types[typ] {
			t.Errorf("no fixture publishes an event of type %s", typ)
		}
	}
}

func ingest(h *harness, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, IngestPath, strings.NewReader(body))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("User-Agent", chromeUA)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestIngestPreflightAndMethods(t *testing.T) {
	h, _ := newIngestHarness(t, nil)
	req := httptest.NewRequest(http.MethodOptions, IngestPath, nil)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		rec.Header().Get("Access-Control-Allow-Headers") != "Content-Type" { // browsers never send a token
		t.Errorf("preflight: %d %v", rec.Code, rec.Header())
	}
	rec = httptest.NewRecorder()
	h.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, IngestPath, nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST, OPTIONS" {
		t.Errorf("GET: %d %v", rec.Code, rec.Header())
	}
}

func TestIngestTokenSkipsRequestBotCheckAndCountsUsage(t *testing.T) {
	h, creds := newIngestHarness(t, nil)
	// The backend's own client user agent is a bot by the list; with a token it does not drop the request.
	ev := `{"site":2,"type":"exception","url":"https://api.example.net/jobs","name":"TimeoutError"}`
	rec := ingest(h, ev, map[string]string{"Authorization": "Bearer " + testToken, "User-Agent": "Go-http-client/1.1"})
	if rec.Code != http.StatusAccepted || len(h.pub.evs) != 1 {
		t.Fatalf("token: %d %s, %d events", rec.Code, rec.Body, len(h.pub.evs))
	}
	if got := h.pub.evs[0]; got.Props[event.PropSource] != "server" || got.Hints != nil {
		t.Errorf("event %+v", got)
	}
	// Without the token the same request is a bot.
	if rec := ingest(h, ev, map[string]string{"User-Agent": "Go-http-client/1.1"}); rec.Code != http.StatusAccepted || len(h.pub.evs) != 1 {
		t.Errorf("anonymous bot: %d, %d events", rec.Code, len(h.pub.evs))
	}
	// /api/event never reads the Authorization header (anonymous, unchanged).
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(ev))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("Authorization", "Bearer "+testTokenRevoked)
	rec = httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || len(h.pub.evs) != 2 || h.pub.evs[1].Props[event.PropSource] != "browser" {
		t.Errorf("/api/event with a header: %d %s", rec.Code, rec.Body)
	}
	if creds.used[[2]int64{1, 7}] != 1 {
		t.Errorf("usage %v", creds.used)
	}
}

func TestIngestRateLimits(t *testing.T) {
	h, _ := newIngestHarness(t, func(o *Options) { o.Rate, o.Burst, o.IngestRate, o.IngestBurst = 1, 2, 1, 3 })
	ev := `{"site":2,"type":"event","name":"x","url":"https://b.de/"}`
	batch := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat(ev+",", n), ",") + "]" }
	tok := map[string]string{"Authorization": "Bearer " + testToken}
	// A token has its own bucket (burst 3), independent of the address.
	if rec := ingest(h, batch(3), tok); rec.Code != http.StatusAccepted {
		t.Fatalf("token burst: %d %s", rec.Code, rec.Body)
	}
	if rec := ingest(h, ev, tok); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Errorf("token over limit: %d", rec.Code)
	}
	if rec := ingest(h, batch(2), nil); rec.Code != http.StatusAccepted {
		t.Errorf("address bucket untouched by the token: %d", rec.Code)
	}
	// A key counts per (address, key): the same address has a fresh bucket with a key.
	keyed := `[{"site":1,"type":"event","name":"x","url":"https://shop.de/","key":"` + testKey1 + `"},` +
		`{"site":1,"type":"event","name":"x","url":"https://shop.de/","key":"` + testKey1 + `"}]`
	if rec := ingest(h, keyed, nil); rec.Code != http.StatusAccepted {
		t.Errorf("key bucket: %d %s", rec.Code, rec.Body)
	}
	if rec := ingest(h, keyed, nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("key bucket over limit: %d", rec.Code)
	}
}

func TestIngestKeyCeiling(t *testing.T) {
	h, _ := newIngestHarness(t, func(o *Options) { o.Rate, o.Burst = 1, 1 }) // ceiling 20 per key
	ev := `{"site":5,"type":"event","name":"x","url":"https://locked.example/"}`
	for i := range 21 {
		req := httptest.NewRequest(http.MethodPost, IngestPath+"?key="+testKey5, strings.NewReader(ev))
		req.RemoteAddr = netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}).String() + ":1" // a new address each time
		req.Header.Set("User-Agent", chromeUA)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		want := http.StatusAccepted
		if i == 20 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("request %d: %d, want %d", i, rec.Code, want)
		}
	}
}

func TestIngestKeyCeilingIgnoresRefusedRequests(t *testing.T) {
	h, _ := newIngestHarness(t, func(o *Options) { o.Rate, o.Burst = 1, 1 }) // ceiling 20 per key
	ev := `{"site":5,"type":"event","name":"x","url":"https://locked.example/"}`
	send := func(addr string) int {
		req := httptest.NewRequest(http.MethodPost, IngestPath+"?key="+testKey5, strings.NewReader(ev))
		req.RemoteAddr = addr + ":1"
		req.Header.Set("User-Agent", chromeUA)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range 30 { // one address hammering: refused by its own bucket, never by the key's ceiling
		want := http.StatusTooManyRequests
		if i == 0 {
			want = http.StatusAccepted
		}
		if got := send("192.0.2.1"); got != want {
			t.Fatalf("request %d: %d, want %d", i, got, want)
		}
	}
	if got := send("192.0.2.2"); got != http.StatusAccepted {
		t.Errorf("another address with the same key: %d", got)
	}
}

func TestExceptionRatePerSite(t *testing.T) {
	h, _ := newIngestHarness(t, func(o *Options) { o.ExceptionRate, o.ExceptionBurst = 5, 10 }) // 2 per address
	exc := `{"site":1,"type":"exception","url":"https://shop.de/","name":"TypeError"}`
	pv := `{"site":1,"type":"pageview","url":"https://shop.de/"}`
	rec := ingest(h, "["+exc+","+exc+","+exc+","+pv+"]", nil)
	if rec.Code != http.StatusAccepted || len(h.pub.evs) != 3 || h.pub.evs[2].Type != event.TypePageview {
		t.Fatalf("%d, %d events", rec.Code, len(h.pub.evs))
	}
	got, _ := RecentDrops(1)
	if got["exception_rate"] < 1 {
		t.Errorf("drops %v", got)
	}
	// Another site has its own bucket.
	if rec := ingest(h, `{"site":2,"type":"exception","url":"https://b.de/","name":"E"}`, nil); rec.Code != http.StatusAccepted || len(h.pub.evs) != 4 {
		t.Errorf("site 2: %d, %d events", rec.Code, len(h.pub.evs))
	}
	// Token requests have their own bucket: forged anonymous exceptions (site 1 is exhausted) cannot silence a backend.
	tok := map[string]string{"Authorization": "Bearer " + testToken}
	if rec := ingest(h, "["+exc+","+exc+"]", tok); rec.Code != http.StatusAccepted || len(h.pub.evs) != 6 {
		t.Errorf("token exceptions: %d, %d events", rec.Code, len(h.pub.evs))
	}
	if rec := ingest(h, "["+strings.Repeat(exc+",", 8)+exc+"]", tok); rec.Code != http.StatusAccepted || len(h.pub.evs) != 14 { // 8 left of 10
		t.Errorf("token bucket over its limit: %d, %d events", rec.Code, len(h.pub.evs))
	}
}

func TestStripURLQueries(t *testing.T) {
	for in, want := range map[string]string{
		"at f (https://x.example/app.js?v=3:10:5)":         "at f (https://x.example/app.js:10:5)",
		"f@https://x.example/a.js?v=1#h:1:2":               "f@https://x.example/a.js:1:2",
		"GET https://api.example/u?token=abc&mail=a@b.de":  "GET https://api.example/u",
		"see HTTP://X.example/p#frag and http://y.example": "see HTTP://X.example/p and http://y.example",
		"no url ?q=1": "no url ?q=1",
		"Shop + 12345678 https://cdn.example/a.js?x=1": "Shop + 12345678 https://cdn.example/a.js",
		// Scheme-relative URLs and absolute paths with a query or fragment.
		"load //cdn.example/x.js?token=abc failed": "load //cdn.example/x.js failed",
		"GET /api/users?email=a@b.c 500":           "GET /api/users 500",
		"/users/:id?x=1":                           "/users/:id",
		"/users/:id#top":                           "/users/:id",
		"fetch(\"/api/q?s=secret\") failed":        "fetch(\"/api/q\") failed",
		"url=/a?b=1, next=/c#d":                    "url=/a, next=/c",
		"see /docs?q=1.":                           "see /docs.",
		"at f (/app/a.js?v=1:10:5)":                "at f (/app/a.js:10:5)",
		// Stack frame formats survive.
		"    at fn (https://x/a.js?v=1:10:5)": "    at fn (https://x/a.js:10:5)",
		"fn@https://x/a.js?v=1:10:5":          "fn@https://x/a.js:10:5",
		"fn@/a.js?v=1:10:5":                   "fn@/a.js:10:5",
		"  File \"/app/x.py\", line 3, in f":  "  File \"/app/x.py\", line 3, in f",
		"\t/srv/x.go:12 +0x1d":                "\t/srv/x.go:12 +0x1d",
		"#0 /var/www/x.php(12): f()":          "#0 /var/www/x.php(12): f()",
		"#1 {main}":                           "#1 {main}",
		"a/b?c and 1/2? and path / ? x":       "a/b?c and 1/2? and path / ? x",
		"x // comment?":                       "x // comment?",
	} {
		if got := stripURLQueries(in); got != want {
			t.Errorf("stripURLQueries(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cutQuery("https://shop.de/p?q=1#top"); got != "https://shop.de/p" {
		t.Errorf("cutQuery = %q", got)
	}
}

func TestExceptionFieldsOnlyOnExceptions(t *testing.T) {
	h, _ := newIngestHarness(t, nil)
	rec := ingest(h, `{"site":1,"type":"pageview","url":"https://shop.de/?q=1","release":"1.0","env":"production","props":{"release":"x"}}`, nil)
	if rec.Code != http.StatusAccepted || len(h.pub.evs) != 1 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if ev := h.pub.evs[0]; ev.URL != "https://shop.de/?q=1" || ev.Props["source"] != "" || ev.Props["env"] != "" || ev.Props["release"] != "x" {
		t.Errorf("pageview %+v", ev) // other types keep their URL and props as before
	}
	if rec := ingest(h, `{"site":1,"type":"pageview","url":"https://shop.de/","env":"Not Valid!"}`, nil); rec.Code != http.StatusAccepted {
		t.Errorf("a bad env on a pageview is ignored, not a 400: %d %s", rec.Code, rec.Body)
	}
	long := strings.Repeat("r", 65)
	if rec := ingest(h, `{"site":1,"type":"exception","url":"https://shop.de/","name":"E","env":" Staging ","release":"`+long+`"}`, nil); rec.Code != http.StatusAccepted ||
		h.pub.evs[len(h.pub.evs)-1].Props["release"] != long[:64] || h.pub.evs[len(h.pub.evs)-1].Props["env"] != "staging" {
		t.Errorf("long release: %d %s %v", rec.Code, rec.Body, h.pub.evs)
	}
	if rec := ingest(h, `{"site":1,"type":"exception","url":"https://shop.de/","name":"E","env":"Prod Env!"}`, nil); rec.Code != http.StatusAccepted ||
		h.pub.evs[len(h.pub.evs)-1].Props["env"] != "" {
		t.Errorf("bad env: %d %s", rec.Code, rec.Body)
	}
}

func TestIngestUsesOverriddenIPForExclusions(t *testing.T) {
	priv := sites.DefaultPrivacy()
	priv.ExcludedIPs = []string{"203.0.113.0/24"}
	h, _ := newIngestHarness(t, func(o *Options) {
		s := o.Sites.(fakeSites)
		s[2] = sites.Site{ID: 2, OrgID: 9, Privacy: &priv}
	})
	tok := map[string]string{"Authorization": "Bearer " + testToken}
	if rec := ingest(h, `{"site":2,"type":"event","name":"x","url":"https://b.de/","ip":"203.0.113.9"}`, tok); rec.Code != http.StatusAccepted || len(h.pub.evs) != 0 {
		t.Errorf("excluded visitor ip: %d, %d events", rec.Code, len(h.pub.evs))
	}
	if rec := ingest(h, `{"site":2,"type":"event","name":"x","url":"https://b.de/","ip":"198.51.100.200","dnt":true}`, tok); len(h.pub.evs) != 0 {
		t.Errorf("forwarded dnt: %d, %d events", rec.Code, len(h.pub.evs))
	}
	if rec := ingest(h, `{"site":2,"type":"event","name":"x","url":"https://b.de/","ip":"198.51.100.200","ua":"`+chromeUA+`"}`, tok); len(h.pub.evs) != 1 ||
		h.pub.evs[0].IP != "198.51.100.0" {
		t.Errorf("visitor ip: %d %+v", rec.Code, h.pub.evs)
	}
	// The visitor id is the browser's: same site, address and forwarded user agent give the same cookieless id.
	h2, _ := newIngestHarness(t, nil)
	req := httptest.NewRequest(http.MethodPost, IngestPath, strings.NewReader(`{"site":2,"type":"pageview","url":"https://b.de/"}`))
	req.RemoteAddr = "198.51.100.200:1"
	req.Header.Set("User-Agent", chromeUA)
	h2.mux.ServeHTTP(httptest.NewRecorder(), req)
	if len(h2.pub.evs) != 1 || h2.pub.evs[0].VisitorID != h.pub.evs[0].VisitorID {
		t.Errorf("token event visitor id %d, browser %v", h.pub.evs[0].VisitorID, h2.pub.evs)
	}
	if slices.ContainsFunc(h.pub.evs, func(e event.Raw) bool { return strings.Contains(e.IP, "200") }) {
		t.Error("raw visitor ip published")
	}
}

// TestIngestServerPropsVisitor: backend events with srv_ properties but without a visitor (no ip and ua, no consent
// id) get a visitor of their subject, so the events of two subjects never chain into one visitor and visit through
// the backend's own address (embed row filters drop such shared visits). With ip and ua they join the browser's visitor.
func TestIngestServerPropsVisitor(t *testing.T) {
	h, _ := newIngestHarness(t, nil)
	tok := map[string]string{"Authorization": "Bearer " + testToken, "User-Agent": "Go-http-client/1.1"}
	send := func(props, extra string) uint64 {
		t.Helper()
		n := len(h.pub.evs)
		body := `{"site":2,"type":"event","name":"report_viewed","url":"https://app.example/r","props":` + props + extra + `}`
		if rec := ingest(h, body, tok); rec.Code != http.StatusAccepted || len(h.pub.evs) != n+1 {
			t.Fatalf("%s %s: %d %s", props, extra, rec.Code, rec.Body)
		}
		return h.pub.evs[n].VisitorID
	}
	a, b := send(`{"srv_customer_id":"A"}`, ""), send(`{"srv_customer_id":"B"}`, "")
	if a == b {
		t.Error("two subjects' backend events share a visitor")
	}
	if send(`{"srv_customer_id":"A","plan":"pro"}`, "") != a {
		t.Error("one subject's backend events do not share a visitor")
	}
	if plain := send(`{"plan":"pro"}`, ""); plain == a || plain == b {
		t.Error("an event without srv_ properties got a subject's visitor")
	}
	if send(`{"srv_customer_id":"A"}`, `,"ip":"203.0.113.7"`) != a {
		t.Error("an ip without ua joined another visitor")
	}
	withVisitor := send(`{"srv_customer_id":"A"}`, `,"ip":"203.0.113.7","ua":"`+chromeUA+`"`)
	if withVisitor == a || send(`{"srv_customer_id":"B"}`, `,"ip":"203.0.113.7","ua":"`+chromeUA+`"`) != withVisitor {
		t.Error("with ip and ua the event does not get the browser's visitor")
	}
}

// ING-11: one client address gets only a share of a site's exception bucket, so forged exceptions from one source
// cannot silence the site's real errors.
func TestExceptionSharePerAddress(t *testing.T) {
	h, _ := newIngestHarness(t, func(o *Options) { o.ExceptionRate, o.ExceptionBurst = 5, 10 }) // 2 per address
	exc := `{"site":1,"type":"exception","url":"https://shop.de/","name":"TypeError"}`
	send := func(addr string) {
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader("["+exc+","+exc+","+exc+"]"))
		req.RemoteAddr = addr + ":1"
		req.Header.Set("User-Agent", chromeUA)
		h.mux.ServeHTTP(httptest.NewRecorder(), req)
	}
	send("192.0.2.1")
	send("192.0.2.1")
	if len(h.pub.evs) != 2 {
		t.Fatalf("one address: %d exceptions, want its share of 2", len(h.pub.evs))
	}
	send("192.0.2.2")
	if len(h.pub.evs) != 4 {
		t.Fatalf("another address: %d exceptions in total, want 4", len(h.pub.evs))
	}
}
