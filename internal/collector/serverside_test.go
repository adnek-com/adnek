package collector

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/bots"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

const (
	gptBotUA = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)"
	googleUA = "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
)

func TestParseLogFormats(t *testing.T) {
	cases := []struct {
		format, line string
		want         logRecord
	}{
		{"combined", `203.0.113.7 - - [10/Oct/2026:13:55:36 +0200] "GET /docs?a=1 HTTP/1.1" 200 2326 "https://www.google.com/" "` + chromeUA + `"`,
			logRecord{ip: netip.MustParseAddr("203.0.113.7"), at: time.Date(2026, 10, 10, 11, 55, 36, 0, time.UTC), method: "GET",
				uri: "/docs?a=1", status: 200, referer: "https://www.google.com/", ua: chromeUA}},
		{"common", `203.0.113.7 - frank [10/Oct/2026:13:55:36 -0700] "GET /a.html HTTP/1.0" 404 -`,
			logRecord{ip: netip.MustParseAddr("203.0.113.7"), at: time.Date(2026, 10, 10, 20, 55, 36, 0, time.UTC), method: "GET", uri: "/a.html", status: 404}},
		{"vhost_combined", `shop.de:443 2001:db8::1 - - [10/Oct/2026:13:55:36 +0000] "GET / HTTP/2.0" 200 5 "-" "say \"hi\""`,
			logRecord{ip: netip.MustParseAddr("2001:db8::1"), at: time.Date(2026, 10, 10, 13, 55, 36, 0, time.UTC), method: "GET", uri: "/",
				status: 200, host: "shop.de", ua: `say "hi"`}},
		{`$remote_addr [$time_local] $host "$request" $status "$http_user_agent" "$http_x_forwarded_for"`,
			`10.0.0.1 [10/Oct/2026:13:55:36 +0000] Shop.DE "GET /p HTTP/1.1" 200 "a\x22b" "198.51.100.9, 10.0.0.1"`,
			logRecord{ip: netip.MustParseAddr("198.51.100.9"), at: time.Date(2026, 10, 10, 13, 55, 36, 0, time.UTC), method: "GET", uri: "/p",
				status: 200, host: "shop.de", ua: `a"b`}},
		{`%h %l %u %t "%r" %>s %b "%{Referer}i" "%{User-Agent}i" %{Host}i`,
			`203.0.113.7 - - [10/Oct/2026:13:55:36 +0000] "GET /x HTTP/1.1" 301 0 "-" "curl/8.0" www.shop.de`,
			logRecord{ip: netip.MustParseAddr("203.0.113.7"), at: time.Date(2026, 10, 10, 13, 55, 36, 0, time.UTC), method: "GET", uri: "/x",
				status: 301, ua: "curl/8.0", host: "www.shop.de"}},
	}
	for _, tc := range cases {
		lp, err := newLogParser(tc.format)
		if err != nil {
			t.Fatalf("%s: %v", tc.format, err)
		}
		got, res := lp.parse(tc.line + "\n")
		tc.want.key = tc.line
		if res != recOK || got != tc.want {
			t.Errorf("%s:\n got %+v (%d)\nwant %+v", tc.format, got, res, tc.want)
		}
	}
	// auto: the first line decides, garbage is invalid, comments are ignored.
	lp, _ := newLogParser("auto")
	if _, res := lp.parse(cases[1].line); res != recOK || lp.format != "common" {
		t.Errorf("auto chose %q (%d)", lp.format, res)
	}
	if _, res := lp.parse("not a log line"); res != recInvalid {
		t.Errorf("garbage = %d", res)
	}
	if _, err := newLogParser("no variables"); err == nil {
		t.Error("format without variables accepted")
	}
}

func TestParseCloudFront(t *testing.T) {
	lp, _ := newLogParser("auto")
	lines := []string{
		"#Version: 1.0",
		"#Fields: date time x-edge-location sc-bytes c-ip cs-method cs(Host) cs-uri-stem sc-status cs(Referer) cs(User-Agent) cs-uri-query cs(Cookie) x-edge-result-type x-edge-request-id x-host-header cs-protocol",
	}
	for _, l := range lines {
		if _, res := lp.parse(l); res != recIgnore {
			t.Fatalf("%q = %d", l, res)
		}
	}
	rec, res := lp.parse("2026-10-10\t13:55:36\tFRA56-C1\t512\t203.0.113.7\tGET\td111.cloudfront.net\t/docs\t200\t-\tMozilla/5.0%20(compatible;%20Googlebot/2.1)\tq=1\t-\tHit\tREQ123==\tshop.de\thttps")
	want := logRecord{ip: netip.MustParseAddr("203.0.113.7"), at: time.Date(2026, 10, 10, 13, 55, 36, 0, time.UTC), method: "GET",
		scheme: "https", host: "shop.de", uri: "/docs?q=1", status: 200, ua: "Mozilla/5.0 (compatible; Googlebot/2.1)", key: "REQ123==",
		source: event.BotSourceCloudFront} // auto-detected: still a CloudFront bot hit
	if res != recOK || rec != want {
		t.Errorf("got %+v (%d)\nwant %+v", rec, res, want)
	}
}

func TestParseCloudflare(t *testing.T) {
	for _, ts := range []string{`1791640536000000000`, `"2026-10-10T13:55:36Z"`, `1791640536`} {
		rec, res := parseCloudflare(`{"ClientIP":"203.0.113.7","ClientRequestHost":"shop.de","ClientRequestMethod":"GET","ClientRequestURI":"/a?b=1",` +
			`"ClientRequestUserAgent":"x","EdgeResponseStatus":200,"EdgeStartTimestamp":` + ts + `,"RayID":"8f00","VerifiedBotCategory":"AI Assistant",` +
			`"RequestHeaders":{"signature-agent":"\"https://chatgpt.com\""}}`)
		if res != recOK || !rec.at.Equal(time.Date(2026, 10, 10, 13, 55, 36, 0, time.UTC)) || rec.key != "8f00" || rec.botCat != bots.AIUser ||
			rec.agent != `"https://chatgpt.com"` || rec.uri != "/a?b=1" || rec.host != "shop.de" || rec.source != event.BotSourceCloudflare {
			t.Errorf("%s: %+v (%d)", ts, rec, res)
		}
	}
	if _, res := parseCloudflare(`{"content":"test"}`); res != recInvalid {
		t.Errorf("Logpush test upload = %d", res)
	}
}

func TestSignedAgent(t *testing.T) {
	for in, want := range map[string]string{
		"": "", `"https://chatgpt.com"`: "chatgpt.com", `sig1="https://Agent.Example.org/path"`: "agent.example.org",
		`"chatgpt.com"`: "chatgpt.com", `"https://<script>"`: "unknown",
	} {
		if got := signedAgent(in); got != want {
			t.Errorf("signedAgent(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeAuth struct{}

func (fakeAuth) Authenticate(r *http.Request, _ bool) (authz.Principal, *iam.Session, error) {
	scopes := map[string][]authz.Permission{"Bearer ingest": {authz.IngestWrite}, "Bearer reader": {authz.StatsRead}}
	s, ok := scopes[r.Header.Get("Authorization")]
	if !ok {
		return authz.Principal{}, nil, iam.ErrUnauthenticated
	}
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 9,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: s},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{9: {Role: authz.RoleAdmin}}}}, nil, nil
}

type fakeOrgSites fakeSites

func (f fakeOrgSites) OrgSites(org uint32) []sites.Site {
	var out []sites.Site
	for _, s := range f {
		if s.OrgID == org && !s.Trashed {
			out = append(out, s)
		}
	}
	return out
}

type ingestHarness struct {
	mux *http.ServeMux
	pub *fakePub
	now time.Time
}

func newServerIngestHarness() *ingestHarness {
	h := &ingestHarness{mux: http.NewServeMux(), pub: &fakePub{}, now: time.Date(2026, 10, 12, 8, 0, 0, 0, time.UTC)}
	ss := fakeSites{
		1: {ID: 1, OrgID: 9, Kind: sites.KindWebsite, Domain: "shop.de", Timezone: "Europe/Berlin"},
		2: {ID: 2, OrgID: 9, Kind: sites.KindWebsite, Domain: "blog.example"},
		3: {ID: 3, OrgID: 8, Kind: sites.KindWebsite, Domain: "other.example"},
		4: {ID: 4, OrgID: 9, Trashed: true},
	}
	c := New(Options{Sites: ss, Salts: &fakeSalts{}, Publisher: h.pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return h.now }})
	c.Routes(h.mux)
	ServerIngest{C: c, Auth: fakeAuth{}, Sites: fakeOrgSites(ss)}.Routes(h.mux)
	return h
}

func (h *ingestHarness) post(path, tok string, body []byte) (*httptest.ResponseRecorder, IngestResult) {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	var res IngestResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec, res
}

// A log of a website in the trash is accepted and dropped (reason site_deleted), like its tracker events; a token
// without ingest:write on it still gets 403, and a site of another org stays unknown.
func TestIngestLogsTrashedSite(t *testing.T) {
	h := newServerIngestHarness()
	log := `shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:36 +0200] "GET / HTTP/1.1" 200 10 "-" "` + chromeUA + `"` + "\n" +
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:37 +0200] "GET /a HTTP/1.1" 200 10 "-" "` + chromeUA + `"` + "\n"
	rec, res := h.post(PathIngestLogs+"?site=4&format=vhost_combined&adnek_debug=1", "ingest", []byte(log))
	if rec.Code != http.StatusAccepted || rec.Header().Get(dropHeader) != "site_deleted" || res.Lines != 2 || res.Skipped["site_deleted"] != 2 {
		t.Errorf("trashed site: %d %q %s", rec.Code, rec.Header().Get(dropHeader), rec.Body)
	}
	if rec, _ := h.post(PathIngestLogs+"?site=4", "reader", []byte(log)); rec.Code != http.StatusForbidden {
		t.Errorf("without ingest:write: %d", rec.Code)
	}
	if len(h.pub.evs) != 0 {
		t.Errorf("published %d events of a trashed site", len(h.pub.evs))
	}
}

func TestIngestLogs(t *testing.T) {
	h := newServerIngestHarness()
	log := strings.Join([]string{
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:36 +0200] "GET /pricing?utm_source=x HTTP/1.1" 200 10 "https://www.google.com/" "` + chromeUA + `"`,
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:37 +0200] "GET /app.css HTTP/1.1" 200 10 "-" "` + chromeUA + `"`,
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:38 +0200] "POST /cart HTTP/1.1" 200 10 "-" "` + chromeUA + `"`,
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:39 +0200] "GET /missing HTTP/1.1" 404 10 "-" "` + chromeUA + `"`,
		`shop.de:443 203.0.113.7 - - [10/Oct/2026:13:55:40 +0200] "GET /api/cart HTTP/1.1" 200 10 "-" "` + chromeUA + `"`,
		`www.blog.example:443 66.249.66.1 - - [10/Oct/2026:13:56:00 +0200] "GET /post HTTP/1.1" 200 10 "-" "` + googleUA + `"`,
		`shop.de:443 20.15.240.1 - - [10/Oct/2026:13:57:00 +0200] "GET /robots.txt HTTP/1.1" 200 10 "-" "` + gptBotUA + `"`,
		`elsewhere.example:443 203.0.113.7 - - [10/Oct/2026:13:58:00 +0200] "GET / HTTP/1.1" 200 10 "-" "` + chromeUA + `"`,
		`garbage`,
		``,
	}, "\n")
	rec, res := h.post(PathIngestLogs+"?format=vhost_combined", "ingest", []byte(log))
	if rec.Code != http.StatusOK || res.Lines != 9 || res.Pageviews != 1 || res.BotHits != 2 ||
		res.Skipped["static"] != 2 || res.Skipped["not_pageview"] != 2 || res.Skipped["unknown_host"] != 1 || res.Skipped["invalid"] != 1 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(h.pub.evs) != 3 {
		t.Fatalf("published %d", len(h.pub.evs))
	}
	pv, gb, gpt := h.pub.evs[0], h.pub.evs[1], h.pub.evs[2]
	if pv.Type != event.TypePageview || pv.SiteID != 1 || pv.OrgID != 9 || !pv.Timestamp.Equal(time.Date(2026, 10, 10, 11, 55, 36, 0, time.UTC)) ||
		pv.URL != "https://shop.de/pricing?utm_source=x" || pv.Referrer != "https://www.google.com/" || pv.IP != "203.0.113.0" ||
		pv.VisitorID == 0 || !pv.ClientEID || pv.UserAgent != chromeUA {
		t.Errorf("pageview = %+v", pv)
	}
	if gb.Type != event.TypeBotHit || gb.SiteID != 2 || gb.Bot == nil || *gb.Bot != (event.BotHit{Name: "Googlebot", Category: bots.Search, Status: 200, Source: event.BotSourceLog}) ||
		gb.IP != "" || gb.UserAgent != "" {
		t.Errorf("googlebot = %+v %+v", gb, gb.Bot)
	}
	if gpt.Bot == nil || gpt.Bot.Name != "GPTBot" || gpt.Bot.Category != bots.AI || gpt.URL != "https://shop.de/robots.txt" {
		t.Errorf("gptbot = %+v", gpt)
	}

	// Importing again publishes the same ids (ingest and bot_hits deduplicate them).
	h.post(PathIngestLogs+"?format=vhost_combined", "ingest", []byte(log))
	for i := range 3 {
		if h.pub.evs[3+i].EventID != h.pub.evs[i].EventID || h.pub.evs[3+i].VisitorID != h.pub.evs[i].VisitorID {
			t.Errorf("re-import line %d: id %s / %s", i, h.pub.evs[3+i].EventID, h.pub.evs[i].EventID)
		}
	}

	// Bots only, explicit site, gzip.
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(log))
	_ = zw.Close()
	h.pub.evs = nil
	if rec, res := h.post(PathIngestLogs+"?format=vhost_combined&site=1&pageviews=false", "ingest", gz.Bytes()); rec.Code != http.StatusOK ||
		res.Pageviews != 0 || res.BotHits != 1 || res.Skipped["people"] != 4 || res.Skipped["unknown_host"] != 2 {
		t.Errorf("bots only: %d %s", rec.Code, rec.Body)
	}

	for name, tc := range map[string]struct {
		path, tok string
		want      int
	}{
		"no token":     {PathIngestLogs, "", http.StatusUnauthorized},
		"bad token":    {PathIngestLogs, "nope", http.StatusUnauthorized},
		"no scope":     {PathIngestLogs + "?site=1", "reader", http.StatusForbidden},
		"foreign site": {PathIngestLogs + "?site=3", "ingest", http.StatusNotFound},
		"bad format":   {PathIngestLogs + "?format=plain", "ingest", http.StatusBadRequest},
		"bad flag":     {PathIngestLogs + "?pageviews=maybe", "ingest", http.StatusBadRequest},
	} {
		if rec, _ := h.post(tc.path, tc.tok, []byte(log)); rec.Code != tc.want {
			t.Errorf("%s: %d, want %d: %s", name, rec.Code, tc.want, rec.Body)
		}
	}
}

func TestIngestCloudflare(t *testing.T) {
	h := newServerIngestHarness()
	lines := `{"ClientIP":"203.0.113.7","ClientRequestHost":"shop.de","ClientRequestMethod":"GET","ClientRequestScheme":"https","ClientRequestURI":"/a","ClientRequestUserAgent":"` + chromeUA + `","EdgeResponseStatus":200,"EdgeStartTimestamp":"2026-10-12T07:59:00Z","RayID":"r1","RequestHeaders":{"signature-agent":"\"https://chatgpt.com\""}}
{"ClientIP":"203.0.113.8","ClientRequestHost":"shop.de","ClientRequestMethod":"GET","ClientRequestURI":"/b","ClientRequestUserAgent":"` + chromeUA + `","EdgeResponseStatus":200,"EdgeStartTimestamp":"2026-10-12T07:59:01Z","RayID":"r2","VerifiedBotCategory":"AI Crawler"}
{"ClientIP":"203.0.113.9","ClientRequestHost":"shop.de","ClientRequestMethod":"GET","ClientRequestURI":"/c","ClientRequestUserAgent":"` + chromeUA + `","EdgeResponseStatus":200,"EdgeStartTimestamp":"2026-10-12T07:59:02Z","RayID":"r3"}
`
	// Default: bots only (the site runs the tracker as well).
	if rec, res := h.post(PathIngestCloudflare, "ingest", []byte(lines)); rec.Code != http.StatusOK || res.BotHits != 1 || res.Skipped["people"] != 2 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if b := h.pub.evs[0].Bot; b == nil || b.Category != bots.AI || b.Source != event.BotSourceCloudflare {
		t.Errorf("bot = %+v", h.pub.evs[0])
	}
	h.pub.evs = nil
	if rec, res := h.post(PathIngestCloudflare+"?pageviews=true", "ingest", []byte(lines)); rec.Code != http.StatusOK || res.Pageviews != 2 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if h.pub.evs[0].AIAgent != "chatgpt.com" || h.pub.evs[2].AIAgent != "" {
		t.Errorf("agents = %q, %q", h.pub.evs[0].AIAgent, h.pub.evs[2].AIAgent)
	}
}

func TestTrackerBotHits(t *testing.T) {
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{Sites: fakeSites{1: {ID: 1, OrgID: 9, Kind: sites.KindWebsite, Domain: "shop.de"}, 2: {ID: 2, OrgID: 9, Kind: sites.KindApp}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Routes(mux)
	body := `[{"site":1,"type":"pageview","url":"https://shop.de/docs?token=secret","props":{"status":"404"}},` +
		`{"site":1,"type":"event","name":"x","url":"https://shop.de/"},{"site":1,"type":"pageview","url":"https://evil.example/"},` +
		`{"site":2,"type":"pageview","url":"https://shop.de/"}]`
	req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(body))
	req.Header.Set("User-Agent", gptBotUA)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || len(pub.evs) != 1 {
		t.Fatalf("status %d, published %d", rec.Code, len(pub.evs))
	}
	ev := pub.evs[0]
	if ev.Type != event.TypeBotHit || ev.Bot == nil || *ev.Bot != (event.BotHit{Name: "GPTBot", Category: bots.AI, Status: 404, Source: event.BotSourceTracker}) ||
		ev.IP != "" || ev.UserAgent != "" || strings.Contains(ev.URL, "secret") {
		t.Errorf("bot hit = %+v %+v", ev, ev.Bot)
	}
}

// ING-8: a #Fields line that names a field twice must not panic on a short line.
func TestW3CDuplicateFields(t *testing.T) {
	lp, _ := newLogParser("cloudfront")
	lp.parse("#Fields: date time date")
	if _, res := lp.parse("2026-03-04\t10:00:00"); res != recInvalid {
		t.Errorf("result %d, want invalid", res)
	}
}
