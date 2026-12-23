package collector

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

const chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

type fakeSites map[uint32]sites.Site

func (f fakeSites) Lookup(_ context.Context, id uint32) (sites.Site, bool) {
	s, ok := f[id]
	return s, ok && !s.Trashed
}

func (f fakeSites) TrashedSite(id uint32) (sites.Site, bool) { return f[id], f[id].Trashed }

type fakeSalts struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (f *fakeSalts) DailySalt(_ context.Context, day time.Time) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return []byte("salt-" + day.Format(time.DateOnly)), nil
}

type fakePub struct {
	mu  sync.Mutex
	evs []event.Raw
	err error
}

func (f *fakePub) Publish(ctx context.Context, ev event.Raw) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.evs = append(f.evs, ev)
	return nil
}

type harness struct {
	mux   *http.ServeMux
	pub   *fakePub
	salts *fakeSalts
	now   time.Time
}

// harnessPrivacy: the defaults, plus the hosts the tests' URLs use besides shop.de.
var harnessPrivacy = func() sites.Privacy {
	p := sites.DefaultPrivacy()
	p.AllowedHosts = []string{"a.de", "localhost"}
	return p
}()

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{mux: http.NewServeMux(), pub: &fakePub{}, salts: &fakeSalts{},
		now: time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)}
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Domain: "shop.de", Privacy: &harnessPrivacy}, 2: {ID: 2, OrgID: 9},
			3: {ID: 3, OrgID: 9, Domain: "www.example.org", TrackingHost: "analytics.example.org", TrackingHostStrict: true, TrackingHostVerified: true},
			4: {ID: 4, OrgID: 9, Trashed: true}},
		Salts:          h.salts,
		Publisher:      h.pub,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		Log:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:            func() time.Time { return h.now },
	}).Routes(h.mux)
	return h
}

func (h *harness) do(method, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/event", strings.NewReader(body))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	req.Header.Set("User-Agent", chromeUA)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

const pageview = `{"site":1,"type":"pageview","url":"https://shop.de/pricing?x=1","ref":"https://google.com/","title":"Pricing","screen":"1920x1080","lang":"de-DE"}`

func TestAcceptSingleAndBatch(t *testing.T) {
	h := newHarness(t)
	rec := h.do(http.MethodPost, pageview, nil)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("single: status %d body %q", rec.Code, rec.Body)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("missing CORS header on POST")
	}
	ev := h.pub.evs[0]
	if ev.OrgID != 9 || ev.SiteID != 1 || ev.Type != "pageview" || ev.URL != "https://shop.de/pricing?x=1" ||
		ev.Referrer != "https://google.com/" || ev.Title != "Pricing" || ev.Screen != "1920x1080" || ev.Language != "de-DE" ||
		ev.UserAgent != chromeUA || !ev.Timestamp.Equal(h.now) || ev.EventID.Version() != 7 || ev.VisitorID == 0 {
		t.Errorf("unexpected raw event: %+v", ev)
	}
	if ev.IP != "198.51.100.0" {
		t.Errorf("IP = %q, want anonymised 198.51.100.0", ev.IP)
	}

	batch := `[` + pageview + `,{"site":2,"type":"event","url":"https://b.de/","name":"signup","value":12.5,"props":{"plan":"pro"}},
		{"site":1,"type":"download","url":"https://shop.de/","name":"https://shop.de/a.pdf"}]`
	if rec := h.do(http.MethodPost, batch, map[string]string{"Content-Type": "application/json"}); rec.Code != http.StatusAccepted {
		t.Fatalf("batch: status %d body %s", rec.Code, rec.Body)
	}
	if len(h.pub.evs) != 4 {
		t.Fatalf("published %d events, want 4", len(h.pub.evs))
	}
	if e := h.pub.evs[2]; e.Name != "signup" || e.Value != 12.5 || e.Props["plan"] != "pro" {
		t.Errorf("custom event: %+v", e)
	}
	if h.salts.calls != 1 {
		t.Errorf("salt loaded %d times, want 1 (cached per day)", h.salts.calls)
	}
}

func TestInvalid(t *testing.T) {
	long := strings.Repeat("a", 2100)
	props31 := "{"
	for i := range 31 {
		if i > 0 {
			props31 += ","
		}
		props31 += `"k` + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `":"v"`
	}
	props31 += "}"
	for _, tc := range []struct{ name, body string }{
		{"empty", ``},
		{"malformed", `{"site":`},
		{"empty batch", `[]`},
		{"batch too big", `[` + strings.TrimSuffix(strings.Repeat(pageview+",", 51), ",") + `]`},
		{"unknown site", `{"site":99,"type":"pageview","url":"https://a.de/"}`},
		{"missing site", `{"type":"pageview","url":"https://a.de/"}`},
		{"bad type", `{"site":1,"type":"click","url":"https://a.de/"}`},
		{"relative url", `{"site":1,"type":"pageview","url":"/pricing"}`},
		{"js url", `{"site":1,"type":"pageview","url":"javascript:alert(1)"}`},
		{"url too long", `{"site":1,"type":"pageview","url":"https://a.de/` + long + `"}`},
		{"title too long", `{"site":1,"type":"pageview","url":"https://a.de/","title":"` + long + `"}`},
		{"event without name", `{"site":1,"type":"event","url":"https://a.de/"}`},
		{"event name too long", `{"site":1,"type":"event","url":"https://a.de/","name":"` + strings.Repeat("n", 201) + `"}`},
		{"outlink without url name", `{"site":1,"type":"outlink","url":"https://a.de/","name":"x"}`},
		{"bad prop key", `{"site":1,"type":"pageview","url":"https://a.de/","props":{"a b":"v"}}`},
		{"prop value too long", `{"site":1,"type":"pageview","url":"https://a.de/","props":{"a":"` + strings.Repeat("v", 257) + `"}}`},
		{"too many props", `{"site":1,"type":"pageview","url":"https://a.de/","props":` + props31 + `}`},
		{"non-string prop", `{"site":1,"type":"pageview","url":"https://a.de/","props":{"a":1}}`},
		{"bad screen", `{"site":1,"type":"pageview","url":"https://a.de/","screen":"big"}`},
		{"one bad in batch", `[` + pageview + `,{"site":1,"type":"nope","url":"https://a.de/"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			rec := h.do(http.MethodPost, tc.body, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400 (body %s)", rec.Code, rec.Body)
			}
			var p struct{ Title, Detail string }
			if err := json.NewDecoder(rec.Body).Decode(&p); err != nil || p.Title == "" || p.Detail == "" {
				t.Errorf("want problem JSON, got %v %+v", err, p)
			}
			if rec.Header().Get("Content-Type") != "application/problem+json" {
				t.Errorf("content type %q", rec.Header().Get("Content-Type"))
			}
			if len(h.pub.evs) != 0 {
				t.Error("invalid request must publish nothing")
			}
		})
	}
}

func TestDropped(t *testing.T) {
	for _, tc := range []struct {
		name string
		hdr  map[string]string
	}{
		{"DNT", map[string]string{"DNT": "1"}},
		{"GPC", map[string]string{"Sec-GPC": "1"}},
		{"empty UA", map[string]string{"User-Agent": ""}},
		{"googlebot", map[string]string{"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"}},
		{"headless", map[string]string{"User-Agent": "Mozilla/5.0 HeadlessChrome/131.0.0.0"}},
		{"curl", map[string]string{"User-Agent": "curl/8.5.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if rec := h.do(http.MethodPost, pageview, tc.hdr); rec.Code != http.StatusAccepted {
				t.Fatalf("status %d, want 202", rec.Code)
			}
			if len(h.pub.evs) != 0 {
				t.Error("dropped request must publish nothing")
			}
		})
	}
}

func TestBodyTooLarge(t *testing.T) {
	h := newHarness(t)
	body := `{"site":1,"type":"pageview","url":"https://a.de/","title":"` + strings.Repeat("x", 70<<10) + `"}`
	if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", rec.Code)
	}
}

func TestCORSAndMethods(t *testing.T) {
	h := newHarness(t)
	rec := h.do(http.MethodOptions, "", map[string]string{"Origin": "https://shop.de", "Access-Control-Request-Method": "POST"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status %d", rec.Code)
	}
	for k, want := range map[string]string{
		"Access-Control-Allow-Origin":  "*",
		"Access-Control-Allow-Methods": "POST, OPTIONS",
		"Access-Control-Allow-Headers": "Content-Type",
		"Access-Control-Max-Age":       "86400",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Error("credentials must not be allowed")
	}
	// The SPA catch-all (roles=all) must not swallow other methods on /api/event.
	h.mux.Handle("/", http.NotFoundHandler())
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		rec := h.do(m, "", nil)
		if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST, OPTIONS" {
			t.Errorf("%s: status %d Allow %q, want 405 POST, OPTIONS", m, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestClientGoneStillPublishes(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // client disconnected after sending the body
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/event", strings.NewReader("["+pageview+","+pageview+"]"))
	req.RemoteAddr = "198.51.100.23:5555"
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || len(h.pub.evs) != 2 {
		t.Fatalf("status %d, published %d, want 202 and 2", rec.Code, len(h.pub.evs))
	}
}

func TestUnavailable(t *testing.T) {
	h := newHarness(t)
	h.pub.err = errors.New("queue down")
	if rec := h.do(http.MethodPost, pageview, nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("publish error: status %d, want 503", rec.Code)
	}
	h = newHarness(t)
	h.salts.err = errors.New("db down")
	if rec := h.do(http.MethodPost, pageview, nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("salt error: status %d, want 503", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	for _, tc := range []struct{ name, remote, xff, want string }{
		{"untrusted remote ignores XFF", "198.51.100.1:1", "1.2.3.4", "198.51.100.1"},
		{"trusted remote uses XFF", "10.0.0.1:1", "203.0.113.7", "203.0.113.7"},
		{"right-most untrusted hop", "10.0.0.1:1", "6.6.6.6, 203.0.113.7, 10.1.1.1", "203.0.113.7"},
		{"all hops trusted", "10.0.0.1:1", "10.2.2.2, 10.1.1.1", "10.2.2.2"},
		{"malformed hop stops", "10.0.0.1:1", "203.0.113.7, garbage", "10.0.0.1"},
		{"no XFF", "10.0.0.1:1", "", "10.0.0.1"},
		{"ipv6 trusted proxy", "[fd00::1]:1", "2001:db8::5", "2001:db8::5"},
		{"v4-mapped remote", "[::ffff:198.51.100.1]:1", "", "198.51.100.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.RemoteAddr = tc.remote
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if got := clientIP(r, trusted).String(); got != tc.want {
				t.Errorf("clientIP = %s, want %s", got, tc.want)
			}
		})
	}
	// Multiple XFF header lines are combined in order.
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "10.0.0.1:1"
	r.Header.Add("X-Forwarded-For", "203.0.113.7")
	r.Header.Add("X-Forwarded-For", "10.3.3.3")
	if got := clientIP(r, trusted).String(); got != "203.0.113.7" {
		t.Errorf("multi-header clientIP = %s", got)
	}
}

func TestTrustedProxyEndToEnd(t *testing.T) {
	h := newHarness(t)
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(pageview))
	req.RemoteAddr = "10.0.0.5:443"
	req.Header.Set("User-Agent", chromeUA)
	req.Header.Set("X-Forwarded-For", "203.0.113.77")
	h.mux.ServeHTTP(httptest.NewRecorder(), req)
	if len(h.pub.evs) != 1 || h.pub.evs[0].IP != "203.0.113.0" {
		t.Fatalf("want anonymised forwarded IP, got %+v", h.pub.evs)
	}
}

func TestAnonymize(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.77":                  "203.0.113.0",
		"2001:db8:abcd:1234:5678::1":    "2001:db8:abcd::",
		"fe80::1%eth0":                  "fe80::",
		"2001:db8:ffff:ffff:ffff::ffff": "2001:db8:ffff::",
	} {
		if got := anonymize(netip.MustParseAddr(in)).String(); got != want {
			t.Errorf("anonymize(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestVisitorID(t *testing.T) {
	ip := netip.MustParseAddr("198.51.100.23")
	a := visitorID([]byte("s1"), 1, ip, chromeUA)
	if a != visitorID([]byte("s1"), 1, ip, chromeUA) {
		t.Fatal("visitor id must be deterministic")
	}
	for name, other := range map[string]uint64{
		"salt": visitorID([]byte("s2"), 1, ip, chromeUA),
		"site": visitorID([]byte("s1"), 2, ip, chromeUA),
		"ip":   visitorID([]byte("s1"), 1, netip.MustParseAddr("198.51.100.24"), chromeUA),
		"ua":   visitorID([]byte("s1"), 1, ip, chromeUA+"x"),
	} {
		if other == a {
			t.Errorf("changing %s must change the visitor id", name)
		}
	}
}

func TestIsBot(t *testing.T) {
	for ua, want := range map[string]bool{
		"": true,
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)":                   true,
		"Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)":                    true,
		"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)":                                 true,
		"TelegramBot (like TwitterBot)":                                                              true,
		"Mozilla/5.0 (Windows NT 6.1; WOW64) AppleWebKit/534+ (KHTML, like Gecko) BingPreview/1.0b":  true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko; Google Web Preview)": true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 HeadlessChrome/120.0.0.0 Safari/537.36":  true,
		"curl/8.4.0":             true,
		"python-requests/2.31.0": true,
		chromeUA:                 false,
		// CUBOT phones and webviews that mention "Preview" are people.
		"Mozilla/5.0 (Linux; Android 10; CUBOT_X30) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36":       false,
		"Mozilla/5.0 (Linux; Android 11; KINGKONG 7 Build/RP1A; CUBOT) AppleWebKit/537.36 Chrome/119.0 Mobile Safari/537.36":            false,
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15 Preview": false,
	} {
		if got := isBot(ua); got != want {
			t.Errorf("isBot(%q) = %v, want %v", ua, got, want)
		}
	}
}

func TestVisitorIDFlow(t *testing.T) {
	h := newHarness(t)
	send := func(body string) uint64 {
		t.Helper()
		before := len(h.pub.evs)
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		return h.pub.evs[before].VisitorID
	}
	cookieless := send(pageview)
	if again := send(pageview); again != cookieless {
		t.Error("same visitor same day must get the same id")
	}
	if got := send(`{"site":1,"type":"pageview","url":"https://a.de/","consent":true,"vid":"0123456789abcdef"}`); got != 0x0123456789abcdef {
		t.Errorf("consented vid = %x, want 0123456789abcdef", got)
	}
	if got := send(`{"site":1,"type":"pageview","url":"https://a.de/","consent":false,"vid":"0123456789abcdef"}`); got != cookieless {
		t.Error("vid without consent must be ignored")
	}
	if got := send(`{"site":1,"type":"pageview","url":"https://a.de/","consent":true,"vid":"XYZ"}`); got != cookieless {
		t.Error("invalid vid must fall back to the cookieless id")
	}
	h.now = h.now.Add(24 * time.Hour)
	if got := send(pageview); got == cookieless {
		t.Error("visitor id must rotate with the daily salt")
	}
	if h.salts.calls != 2 {
		t.Errorf("salt loads = %d, want 2", h.salts.calls)
	}
}

func TestPrivacySettings(t *testing.T) {
	strict := sites.DefaultPrivacy()
	strict.ExcludedIPs = []string{"203.0.113.0/24", "2001:db8::/32"}
	strict.ExcludedUserAgents = []string{"uptimemonitor"}
	strict.ExcludedQueryParams = []string{"ref_id"}
	strict.StoreIPNone = true
	if err := strict.Validate(); err != nil {
		t.Fatal(err)
	}
	lax := sites.DefaultPrivacy()
	lax.RespectDNT = false

	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites:     fakeSites{1: {ID: 1, OrgID: 9, Privacy: &strict}, 2: {ID: 2, OrgID: 9, Privacy: &lax}},
		Salts:     &fakeSalts{},
		Publisher: pub,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).Routes(mux)
	post := func(body, remote string, hdr map[string]string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("User-Agent", chromeUA)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status %d %s, want 202", rec.Code, rec.Body)
		}
	}
	ev := func(site int) string {
		return `{"site":` + string(rune('0'+site)) + `,"type":"pageview","url":"https://a.de/p?x=1&Email=a%40b.de&REF_ID=7&utm_source=nl#access_token=s&k=v","ref":"https://b.de/?token=t"}`
	}

	for name, tc := range map[string]struct {
		body, remote string
		hdr          map[string]string
	}{
		"excluded IPv4 range": {ev(1), "203.0.113.9:1", nil},
		"excluded IPv6 range": {ev(1), "[2001:db8::1]:1", nil},
		"excluded user agent": {ev(1), "198.51.100.1:1", map[string]string{"User-Agent": chromeUA + " UptimeMonitor/1.0"}},
		"DNT respected":       {ev(1), "198.51.100.1:1", map[string]string{"DNT": "1"}},
		"GPC respected":       {ev(1), "198.51.100.1:1", map[string]string{"Sec-GPC": "1"}},
	} {
		post(tc.body, tc.remote, tc.hdr)
		if len(pub.evs) != 0 {
			t.Fatalf("%s: published %d events, want 0", name, len(pub.evs))
		}
	}

	// A batch drops only the excluded site's events; DNT is ignored where respect_dnt is off.
	post(`[`+ev(1)+`,`+ev(2)+`]`, "198.51.100.1:1", map[string]string{"DNT": "1"})
	if len(pub.evs) != 1 || pub.evs[0].SiteID != 2 {
		t.Fatalf("published %+v, want only site 2", pub.evs)
	}
	if e := pub.evs[0]; e.URL != "https://a.de/p?x=1&REF_ID=7&utm_source=nl#k=v" || e.Referrer != "https://b.de/" || e.IP == "" {
		t.Errorf("site 2 (defaults only): url %q ref %q ip %q", e.URL, e.Referrer, e.IP)
	}

	post(ev(1), "198.51.100.1:1", nil)
	if e := pub.evs[1]; e.URL != "https://a.de/p?x=1&utm_source=nl#k=v" || e.IP != "" {
		t.Errorf("site 1: url %q ip %q; want site param stripped and no IP", e.URL, e.IP)
	}
}

func TestStripParams(t *testing.T) {
	p := sites.Privacy{ExcludedQueryParams: []string{"cid"}}
	for in, want := range map[string]string{
		"":                                   "",
		"https://a.de/":                      "https://a.de/",
		"https://a.de/?token=1":              "https://a.de/",
		"https://a.de/?a=1&token=2&b":        "https://a.de/?a=1&b",
		"https://a.de/?cid=1&CID=2&c%69d=3":  "https://a.de/",
		"https://a.de/?q=a%20b&mail":         "https://a.de/?q=a%20b",
		"https://a.de/#/r?otp=1&x=2":         "https://a.de/#/r?x=2",
		"https://a.de/#section":              "https://a.de/#section",
		"https://a.de/?utm_source=x&pwd=y#k": "https://a.de/?utm_source=x#k",
		"not a url?session=1":                "not a url",
	} {
		if got := stripParams(in, p); got != want {
			t.Errorf("stripParams(%q) = %q, want %q", in, got, want)
		}
	}
}

// A site created after the registry's last refresh is accepted at once: the miss triggers a reload.
func TestUnknownSiteRefreshesRegistry(t *testing.T) {
	var mu sync.Mutex
	list, loads := []sites.Site{{ID: 1, OrgID: 9}}, 0
	reg := sites.NewRegistry(func(context.Context) ([]sites.Site, error) {
		mu.Lock()
		defer mu.Unlock()
		loads++
		return append([]sites.Site(nil), list...), nil
	}, time.Hour, slog.New(slog.DiscardHandler))
	if err := reg.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{Sites: reg, Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.DiscardHandler)}).Routes(mux)
	post := func(site string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(`{"site":`+site+`,"type":"pageview","url":"https://a.de/"}`))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", chromeUA)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	mu.Lock()
	list = append(list, sites.Site{ID: 2, OrgID: 9})
	mu.Unlock()
	if code := post("2"); code != http.StatusAccepted {
		t.Fatalf("new site: status %d, want 202", code)
	}
	if loads != 2 {
		t.Errorf("loads = %d, want 2", loads)
	}
	// Random ids within the rate-limit window are rejected without reloading.
	for i := range 50 {
		if code := post(strconv.Itoa(5000 + i)); code != http.StatusBadRequest {
			t.Fatalf("unknown site: status %d, want 400", code)
		}
	}
	if loads > 3 {
		t.Errorf("flood of unknown ids caused %d loads, want ≤ 3", loads)
	}
}

// A site in strict mode accepts events only via its tracking host (Host, or X-Forwarded-Host from a trusted
// proxy); others are dropped with 202 and counted as reason tracking_host, on both endpoints.
func TestStrictTrackingHost(t *testing.T) {
	h := newHarness(t)
	const ev = `{"site":3,"type":"pageview","url":"https://www.example.org/"}`
	dropped := func() float64 {
		var m dto.Metric
		_ = droppedTotal.WithLabelValues(srcAdnek, "tracking_host").Write(&m)
		return m.GetCounter().GetValue()
	}
	send := func(path, body, host, remote, xfh string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Host, req.RemoteAddr = host, remote
		req.Header.Set("User-Agent", chromeUA)
		if xfh != "" {
			req.Header.Set("X-Forwarded-Host", xfh)
		}
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		return rec.Code
	}
	before := dropped()
	for _, tc := range []struct {
		host, remote, xfh string
		ok                bool
	}{
		{"analytics.example.org", "198.51.100.23:1", "", true},
		{"ANALYTICS.example.org:443", "198.51.100.23:1", "", true},
		{"adnek:8080", "10.0.0.5:1", "analytics.example.org", true},                  // trusted proxy
		{"analytics.example.com", "198.51.100.23:1", "", false},                      // the admin host
		{"analytics.example.com", "198.51.100.23:1", "analytics.example.org", false}, // XFH from an untrusted peer
	} {
		n := len(h.pub.evs)
		if code := send("/api/event", ev, tc.host, tc.remote, tc.xfh); code != http.StatusAccepted {
			t.Fatalf("%+v: status %d", tc, code)
		}
		if got := len(h.pub.evs) > n; got != tc.ok {
			t.Errorf("%+v: published %v, want %v", tc, got, tc.ok)
		}
	}
	if d := dropped() - before; d != 2 {
		t.Errorf("tracking_host drops = %v, want 2", d)
	}
	// Matomo-compatible endpoint: same rule.
	n := len(h.pub.evs)
	send("/matomo.php?idsite=3&rec=1&url=https%3A%2F%2Fwww.example.org%2F", "", "analytics.example.com", "198.51.100.23:1", "")
	send("/matomo.php?idsite=3&rec=1&url=https%3A%2F%2Fwww.example.org%2F", "", "analytics.example.org", "198.51.100.23:1", "")
	if len(h.pub.evs) != n+1 {
		t.Errorf("matomo: published %d, want 1", len(h.pub.evs)-n)
	}
	// Without strict mode every host is accepted (site 1 has no tracking host).
	if send("/api/event", pageview, "anything.example", "198.51.100.23:1", ""); len(h.pub.evs) != n+2 {
		t.Error("non-strict site dropped an event")
	}
}

// URL rewrite rules of a site apply to the stored URL and referrer (the worker takes the path from the URL), so ids
// in paths never reach storage (T-05).
func TestURLRulesRewriteBeforeStorage(t *testing.T) {
	p := sites.DefaultPrivacy()
	p.URLRules = []sites.URLRule{{Pattern: `^/workouts/\d+`, Replacement: "/workouts/:id"},
		{Pattern: `token=(\w+)`, Replacement: "leak=$1"}} // rules see the URL without removed parameters
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{Sites: fakeSites{1: {ID: 1, OrgID: 9, Privacy: &p}}, Salts: &fakeSalts{}, Publisher: pub,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Routes(mux)
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(
		`{"site":1,"type":"pageview","url":"https://a.de/workouts/123?token=t&x=1","ref":"https://a.de/workouts/77/edit"}`))
	req.RemoteAddr = "198.51.100.1:1"
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || len(pub.evs) != 1 {
		t.Fatalf("status %d, %d events", rec.Code, len(pub.evs))
	}
	if e := pub.evs[0]; e.URL != "https://a.de/workouts/:id?x=1" || e.Referrer != "https://a.de/workouts/:id/edit" {
		t.Errorf("url %q ref %q, want the rewritten ones", e.URL, e.Referrer)
	}
}

// A pending tracking host is not served (the snippet still uses the adnek host), so strict mode waits for its DNS
// verification (GAP-1).
func TestStrictPendingTrackingHost(t *testing.T) {
	s := sites.Site{TrackingHost: "t.example.org", TrackingHostStrict: true}
	if !viaTrackingHost(s, "analytics.example.com") {
		t.Error("pending host: strict mode applied")
	}
	s.TrackingHostVerified = true
	if viaTrackingHost(s, "analytics.example.com") || !viaTrackingHost(s, "t.example.org") {
		t.Error("verified host: strict mode not applied")
	}
}
