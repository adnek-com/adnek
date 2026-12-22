package collector

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/adnek-com/adnek/internal/session"
)

// The opt-out cookie of the tracking host: set and deleted by the endpoints (credentialed CORS for the page's
// origin), reported by GET, and every event request that carries it is dropped.
func TestOptOut(t *testing.T) {
	h := newHarness(t)
	call := func(method, path, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Origin", "https://www.shop.de")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		return rec
	}
	rec := call(http.MethodPost, "/api/optout", "")
	c := rec.Result().Cookies()
	if rec.Code != http.StatusNoContent || len(c) != 1 || c[0].Name != "adnek_ignore" || c[0].Value != "1" ||
		c[0].MaxAge != 395*24*3600 || !c[0].Secure || !c[0].HttpOnly || c[0].SameSite != http.SameSiteNoneMode {
		t.Fatalf("POST /api/optout = %d %+v", rec.Code, c)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://www.shop.de" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("CORS = %q, want the page origin with credentials", got)
	}
	if rec := call(http.MethodPost, "/api/optin?site=1", "adnek_ignore=1"); rec.Code != http.StatusNoContent ||
		len(rec.Result().Cookies()) != 1 || rec.Result().Cookies()[0].MaxAge != -1 {
		t.Errorf("POST /api/optin = %d %+v, want the cookie deleted", rec.Code, rec.Result().Cookies())
	}
	if got := call(http.MethodGet, "/api/optout", "app_session=x; adnek_ignore=1").Body.String(); got != `{"opted_out":true}` {
		t.Errorf("GET opted out = %s", got)
	}
	if got := call(http.MethodGet, "/api/optout", "").Body.String(); got != `{"opted_out":false}` {
		t.Errorf("GET not opted out = %s", got)
	}

	if rec := h.do(http.MethodPost, pageview, map[string]string{"Cookie": "adnek_ignore=1"}); rec.Code != http.StatusAccepted {
		t.Fatalf("event with opt-out cookie = %d", rec.Code)
	}
	if len(h.pub.evs) != 0 {
		t.Fatalf("opted-out event published: %+v", h.pub.evs)
	}
	h.do(http.MethodPost, pageview, map[string]string{"Cookie": "adnek_ignore=0; other=1"})
	if len(h.pub.evs) != 1 {
		t.Fatalf("published %d events without opt-out, want 1", len(h.pub.evs))
	}
}

// Without consent the tracker sends no language: the collector takes the Accept-Language header's first tag.
func TestHeaderLanguage(t *testing.T) {
	h := newHarness(t)
	hdr := map[string]string{"Accept-Language": "de-AT,de;q=0.9,en;q=0.5"}
	h.do(http.MethodPost, `{"site":1,"type":"pageview","url":"https://shop.de/"}`, hdr)
	h.do(http.MethodPost, pageview, hdr) // the tracker's language (with consent) wins
	if len(h.pub.evs) != 2 || h.pub.evs[0].Language != "de-AT" || h.pub.evs[1].Language != "de-DE" {
		t.Fatalf("languages = %+v", h.pub.evs)
	}
}

// A consented event carries the cookieless id of the same request as alias for the worker; cookieless events do not.
func TestConsentAlias(t *testing.T) {
	h := newHarness(t)
	h.do(http.MethodPost, `{"site":1,"type":"pageview","url":"https://shop.de/?utm_campaign=spring"}`, nil)
	h.do(http.MethodPost, `{"site":1,"type":"pageview","url":"https://shop.de/next","consent":true,"vid":"00000000000000c8","props":{"plan":"pro"}}`, nil)
	if len(h.pub.evs) != 2 {
		t.Fatalf("published %d", len(h.pub.evs))
	}
	land, next := h.pub.evs[0], h.pub.evs[1]
	if _, ok := land.Props[session.AliasProp]; ok {
		t.Errorf("cookieless event carries an alias: %q", land.Props)
	}
	if next.VisitorID != 0xc8 || next.Props[session.AliasProp] != strconv.FormatUint(land.VisitorID, 16) ||
		next.Props["plan"] != "pro" {
		t.Errorf("consented event: vid %x props %q, want alias %x", next.VisitorID, next.Props, land.VisitorID)
	}
}

// ING-3: only a page of a website tracked here may opt a visitor back in; any other origin (a third party's page, a
// cross-site form post) gets 403 and the cookie stays.
func TestOptInNeedsSiteOrigin(t *testing.T) {
	h := newHarness(t)
	for name, tc := range map[string]struct{ path, origin string }{
		"foreign origin": {"/api/optin?site=1", "https://evil.example"},
		"no site":        {"/api/optin", "https://www.shop.de"},
		"unknown site":   {"/api/optin?site=99", "https://www.shop.de"},
		"no origin":      {"/api/optin?site=1", ""},
		"alias":          {"/optin?site=1", "https://evil.example"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		req.Header.Set("Cookie", "adnek_ignore=1")
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
			t.Errorf("%s: %d %+v, want 403 and the cookie kept", name, rec.Code, rec.Result().Cookies())
		}
	}
}

// ING-2: the opt-out cookie holds on /matomo.php too: answered like a tracked request, nothing published.
func TestOptOutMatomo(t *testing.T) {
	h := newHarness(t)
	const q = "/matomo.php?idsite=1&rec=1&url=https%3A%2F%2Fshop.de%2F"
	if rec := h.matomo(http.MethodGet, q, "", map[string]string{"Cookie": "adnek_ignore=1"}); rec.Code != http.StatusOK ||
		rec.Header().Get("Content-Type") != "image/gif" || len(h.pub.evs) != 0 {
		t.Fatalf("opted out: %d %q, published %d", rec.Code, rec.Header().Get("Content-Type"), len(h.pub.evs))
	}
	h.matomo(http.MethodGet, q, "", nil)
	if len(h.pub.evs) != 1 {
		t.Fatalf("published %d without opt-out, want 1", len(h.pub.evs))
	}
}
