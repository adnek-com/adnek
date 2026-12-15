package collector

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// U-02: drops are counted per site and reason, and only debug requests learn their own fate.
func TestDropDiagnostics(t *testing.T) {
	h := newHarness(t)
	send := func(path, body string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", chromeUA)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		return rec
	}
	before, err := RecentDrops(1)
	if err != nil {
		t.Fatal(err)
	}
	offHost := `{"site":1,"type":"pageview","url":"https://staging.other.de/"}`
	for _, c := range []struct {
		path, body string
		hdr        map[string]string
		header     string // X-Adnek-Drop
	}{
		{"/api/event", pageview, map[string]string{"Sec-GPC": "1"}, ""}, // no debug: nothing told
		{"/api/event?adnek_debug=1", pageview, map[string]string{"DNT": "1"}, "dnt"},
		{"/api/event?adnek_debug=1", offHost, nil, "host"},
		{"/api/event?adnek_debug=1", "[" + pageview + "," + offHost + "]", map[string]string{"DNT": "1"}, "dnt, host"},
		{"/api/event?adnek_debug=1", pageview, map[string]string{"User-Agent": "Mozilla/5.0 HeadlessChrome/131.0.0.0"}, "bot_automation"},
		{"/api/event?adnek_debug=1", pageview, nil, ""},                                                                     // accepted
		{"/api/event?adnek_debug=1", `{"site":1,"type":"pageview","url":"https://shop.de/","uid":"u1"}`, nil, UIDNoConsent}, // kept, without its user id
	} {
		rec := send(c.path, c.body, c.hdr)
		if rec.Code != http.StatusAccepted || rec.Header().Get(dropHeader) != c.header {
			t.Errorf("%s %s: %d %q, want 202 %q", c.path, c.body, rec.Code, rec.Header().Get(dropHeader), c.header)
		}
		if c.header != "" && rec.Header().Get("Access-Control-Expose-Headers") != dropHeader {
			t.Errorf("%s: drop header not exposed to the tracker", c.body)
		}
	}
	after, err := RecentDrops(1)
	if err != nil {
		t.Fatal(err)
	}
	for reason, want := range map[string]int64{"dnt": 3, "host": 2, "bot_automation": 1, UIDNoConsent: 1} {
		if got := after[reason] - before[reason]; got != want {
			t.Errorf("%s: %d drops counted, want %d", reason, got, want)
		}
	}
	if got, _ := RecentDrops(99); len(got) != 0 {
		t.Errorf("unknown site: %v", got)
	}
}

// A site in the trash: its events, recordings and bot requests are accepted and dropped (reason site_deleted), not
// refused as an unknown site, so a restored site was never told off and nothing is stored meanwhile.
func TestTrashedSiteDropped(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct{ path, body, ua string }{
		{"/api/event?adnek_debug=1", `{"site":4,"type":"pageview","url":"https://a.de/"}`, chromeUA},
		{"/api/event?adnek_debug=1", `{"site":4,"type":"pageview","url":"https://a.de/"}`, "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"},
		{"/api/rec?adnek_debug=1", `{"site":4,"id":"00112233445566778899aabbccddeeff","vid":"0123456789abcdef","seq":0,"part":0,"parts":1,` +
			`"start":1772618400000,"end":1772618405000,"url":"https://a.de/"}` + "\n\x1f\x8bdata", chromeUA},
	} {
		req := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(c.body))
		req.RemoteAddr = "198.51.100.23:5555"
		req.Header.Set("User-Agent", c.ua)
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted || rec.Header().Get(dropHeader) != "site_deleted" {
			t.Errorf("trashed site %s (%s): %d %q, want 202 site_deleted", c.path, c.ua, rec.Code, rec.Header().Get(dropHeader))
		}
	}
	if len(h.pub.evs) != 0 {
		t.Errorf("published %d events of a trashed site", len(h.pub.evs))
	}
	if code := h.do(http.MethodPost, `{"site":99,"type":"pageview","url":"https://a.de/"}`, nil).Code; code != http.StatusBadRequest {
		t.Errorf("unknown site: %d, want 400", code)
	}
}
