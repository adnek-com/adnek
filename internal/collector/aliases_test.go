package collector

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The neutral aliases answer like their targets: events are published, the opt-out cookie is set, scripts are
// served and other methods get the target's 405.
func TestAliases(t *testing.T) {
	h := newHarness(t)
	h.mux.HandleFunc("GET /adnek.js", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("tracker")) })
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "https://www.shop.de")
		req.Header.Set("User-Agent", chromeUA)
		req.RemoteAddr = "198.51.100.23:5555"
		rec := httptest.NewRecorder()
		h.mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(http.MethodPost, "/e", pageview); rec.Code != http.StatusAccepted || len(h.pub.evs) != 1 {
		t.Fatalf("POST /e = %d, %d events", rec.Code, len(h.pub.evs))
	}
	if rec := call(http.MethodGet, "/e", ""); rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST, OPTIONS" {
		t.Errorf("GET /e = %d %v", rec.Code, rec.Header())
	}
	if rec := call(http.MethodOptions, "/e", ""); rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("OPTIONS /e = %d", rec.Code)
	}
	if rec := call(http.MethodPost, "/optout", ""); rec.Code != http.StatusNoContent || len(rec.Result().Cookies()) != 1 {
		t.Errorf("POST /optout = %d %v", rec.Code, rec.Result().Cookies())
	}
	if rec := call(http.MethodGet, "/optout", ""); rec.Body.String() != `{"opted_out":false}` {
		t.Errorf("GET /optout = %s", rec.Body)
	}
	if rec := call(http.MethodPost, "/optin?site=1", ""); rec.Code != http.StatusNoContent {
		t.Errorf("POST /optin = %d", rec.Code)
	}
	if rec := call(http.MethodGet, "/a.js", ""); rec.Body.String() != "tracker" {
		t.Errorf("GET /a.js = %d %s", rec.Code, rec.Body)
	}
}
