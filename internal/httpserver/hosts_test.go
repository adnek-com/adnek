package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/auth"
)

// Every route of a full ("all" roles) process, by host kind: admin hosts serve all, tracking hosts only the
// collector surface, unknown hosts all unless strict.
func TestHostPolicy(t *testing.T) {
	routes := []string{"/adnek.js", "/api/event", "/api/optout", "/api/optin", "/matomo.php", "/piwik.php", "/healthz", "/a.js", "/e", "/optout", "/readyz", "/", "/sites/1",
		"/api/v1/sites", "/mcp", "/oauth/token", "/.well-known/oauth-authorization-server", "/settings/tracking"}
	collector := map[string]bool{"/adnek.js": true, "/api/event": true, "/api/optout": true, "/api/optin": true, "/matomo.php": true, "/piwik.php": true, "/healthz": true,
		"/a.js": true, "/e": true, "/optout": true}
	for _, strict := range []bool{false, true} {
		s := newTestServer()
		s.SetInstanceID("abc", nil)
		s.Mux().HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("routed")) })
		s.SetHostPolicy(HostPolicy{
			Admin:     []string{"analytics.example.com", "localhost"},
			Tracking:  func(h string) bool { return h == "analytics.example.org" || h == "analytics.site-b.test" },
			Strict:    strict,
			Collector: true,
			Trusted:   []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		})
		h := s.handler()
		for _, tc := range []struct {
			host, remote, xfh string
			want              func(path string) bool
		}{
			{"analytics.example.com", "", "", func(string) bool { return true }},
			{"Analytics.Example.com:443", "", "", func(string) bool { return true }},
			{"localhost:8080", "", "", func(string) bool { return true }},
			{"analytics.example.org", "", "", func(p string) bool { return collector[p] }},
			{"ANALYTICS.site-b.test.", "", "", func(p string) bool { return collector[p] }},
			// A trusted proxy's X-Forwarded-Host decides; an untrusted peer's is ignored.
			{"adnek:8080", "10.1.1.1:1", "analytics.example.org", func(p string) bool { return collector[p] }},
			{"analytics.example.com", "203.0.113.9:1", "analytics.example.org", func(string) bool { return true }},
			{"unknown.example", "", "", func(string) bool { return !strict }},
			{"10.0.0.7:8080", "", "", func(p string) bool { return !strict || p == "/healthz" || p == "/readyz" }},
		} {
			for _, path := range routes {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Host = tc.host
				if tc.remote != "" {
					req.RemoteAddr = tc.remote
				}
				if tc.xfh != "" {
					req.Header.Set("X-Forwarded-Host", tc.xfh)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if got := rec.Code != http.StatusNotFound; got != tc.want(path) {
					t.Errorf("strict=%v host %q (xfh %q) %s: served=%v (code %d)", strict, tc.host, tc.xfh, path, got, rec.Code)
				}
				if rec.Code == http.StatusNotFound && rec.Body.String() != "404 page not found\n" {
					t.Errorf("404 leaks %q", rec.Body.String())
				}
			}
		}
	}
}

func TestHealthzInstance(t *testing.T) {
	s := newTestServer()
	s.SetInstanceID("0123456789abcdef", nil)
	if got := get(t, s.handler(), "/healthz").Header().Get("adnek-Instance"); got != "0123456789abcdef" {
		t.Errorf("adnek-Instance = %q", got)
	}
}

// With a probe key /healthz names the instance only to the signed tracking host check, so anyone else cannot link
// a first-party tracking host to the instance behind it (EDGE-8).
func TestHealthzInstanceNeedsProbe(t *testing.T) {
	key := []byte("probe key")
	s := newTestServer()
	s.SetInstanceID("0123456789abcdef", key)
	for probe, want := range map[string]string{
		"": "", "1.abc": "", auth.InstanceProbe([]byte("other key"), time.Now()): "",
		auth.InstanceProbe(key, time.Now().Add(-time.Hour)): "", auth.InstanceProbe(key, time.Now()): "0123456789abcdef",
	} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		r.Header.Set(auth.ProbeHeader, probe)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if got := w.Header().Get("adnek-Instance"); got != want || w.Code != http.StatusOK {
			t.Errorf("probe %q: %d adnek-Instance = %q, want %q", probe, w.Code, got, want)
		}
	}
}

func TestTLSAllowed(t *testing.T) {
	asked := ""
	h := TLSAllowed([]string{"analytics.example.com"}, func(_ context.Context, host string) bool {
		asked = host
		return host == "analytics.example.org"
	})
	for q, want := range map[string]int{
		"?domain=analytics.example.com": 200, "?domain=ANALYTICS.example.org.": 200, "?domain=analytics.site-b.test": 404,
		"?domain=": 404, "": 404, "?domain=localhost": 404,
	} {
		if rec := get(t, h, "/internal/tls-allowed"+q); rec.Code != want {
			t.Errorf("%s: %d, want %d", q, rec.Code, want)
		}
	}
	if get(t, h, "/internal/tls-allowed?domain=+Analytics.Site-B.TEST.+"); asked != "analytics.site-b.test" {
		t.Errorf("asked %q: lookups get the normalised host", asked)
	}
	// Mounted on the internal (metrics) port only.
	s := newTestServer()
	s.HandleInternal("GET /internal/tls-allowed", h)
	if get(t, s.internal, "/internal/tls-allowed?domain=analytics.example.org").Code != 200 {
		t.Error("not served on the internal port")
	}
	if get(t, s.handler(), "/internal/tls-allowed?domain=analytics.example.org").Code != 404 {
		t.Error("served on the public port")
	}
}

// Without the collector role (api pods) a tracking host gets only /healthz: the collector paths would reach the UI.
func TestHostPolicyWithoutCollector(t *testing.T) {
	p := HostPolicy{Admin: []string{"analytics.example.com"}, Tracking: func(h string) bool { return h == "analytics.example.org" }}
	for path, want := range map[string]bool{"/healthz": true, "/adnek.js": false, "/api/event": false, "/matomo.php": false, "/": false} {
		if got := p.allows("analytics.example.org", path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}
