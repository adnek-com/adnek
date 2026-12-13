package httpserver

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/adnek-com/adnek/internal/auth"
)

// collectorPaths are the only routes a tracking host serves (docs/tracking/multi-domain.md).
var collectorPaths = []string{"/adnek.js", "/adnek-ext.js", "/adnek-hm.js", "/adnek-rec.js", "/adnek-errors.js", "/api/event", "/api/v1/ingest/events", "/api/rec", "/api/optout", "/api/optin", "/matomo.php", "/piwik.php", "/healthz",
	"/a.js", "/a-ext.js", "/a-hm.js", "/a-rec.js", "/a-errors.js", "/e", "/r", "/optout", "/optin"} // neutral aliases (collector/aliases.go)

// HostPolicy separates the admin surface from first-party tracking hosts by the request host (auth.RequestHost):
//   - admin hosts (ADNEK_BASE_URL's host, ADNEK_ADMIN_HOSTS) serve everything;
//   - tracking hosts serve only collectorPaths, everything else is a plain 404 (UI, REST, MCP, OAuth, /readyz); in a
//     process without the collector role only /healthz (the other paths would fall through to the UI);
//   - other hosts serve everything, unless Strict (ADNEK_STRICT_HOSTS): then 404, except /healthz and /readyz on
//     IP addresses and localhost, which is how probes and the container healthcheck connect.
type HostPolicy struct {
	Admin    []string               // lower case, no port
	Tracking func(host string) bool // nil: no tracking hosts
	Strict   bool
	Trusted  []netip.Prefix // peers whose X-Forwarded-Host is believed (ADNEK_TRUSTED_PROXIES)
	// Collector: this process serves the collector routes.
	Collector bool
}

func (p *HostPolicy) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.allows(auth.RequestHost(r, p.Trusted), r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

func (p *HostPolicy) allows(host, path string) bool {
	switch {
	case slices.Contains(p.Admin, host):
		return true
	case p.Tracking != nil && p.Tracking(host):
		return path == "/healthz" || (p.Collector && slices.Contains(collectorPaths, path))
	case !p.Strict:
		return true
	}
	_, err := netip.ParseAddr(host)
	return (err == nil || host == "localhost") && (path == "/healthz" || path == "/readyz")
}

// TLSAllowed answers Caddy's on-demand TLS "ask" (GET ?domain=<host>): 200 for an admin host or a host for which
// known reports true (a configured tracking host), else 404. Caddy only requests certificates for 200, so random
// SNI names cannot make it hit ACME rate limits. Mount it on the internal port (HandleInternal).
func TLSAllowed(admin []string, known func(ctx context.Context, host string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.URL.Query().Get("domain")), "."))
		if host != "" && (slices.Contains(admin, host) || (known != nil && known(r.Context(), host))) {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	})
}
