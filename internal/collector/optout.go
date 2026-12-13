package collector

import (
	"net/http"
	"strings"
)

// The opt-out lives on the tracking host, not on the tracked page (docs/tracking/README.md#opt-out):
// adnek('optout') posts to /api/optout, which sets the cookie optOutCookie on the tracking host; the browser then
// sends it with every event to that host, from every site and subdomain that tracks through it, and the collector
// drops those events. The page itself reads and stores nothing, so cookieless tracking needs no device access
// until a visitor opts out, and the opt-out holds across sibling subdomains.
const (
	optOutCookie = "adnek_ignore"
	optOutMaxAge = 395 * 24 * 60 * 60 // 13 months
)

// optedOut reports whether the request carries the opt-out cookie.
func optedOut(r *http.Request) bool {
	c, err := r.Cookie(optOutCookie)
	return err == nil && c.Value == "1"
}

// optOutRoutes mounts POST /api/optout and /api/optin (set or delete the cookie, 204) and GET /api/optout
// ({"opted_out": bool}, for an opt-out widget's state).
func optOutRoutes(mux *http.ServeMux) {
	set := func(on bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			optOutCORS(w, r)
			c := &http.Cookie{Name: optOutCookie, Value: "1", Path: "/", MaxAge: optOutMaxAge, HttpOnly: true, Secure: true, //nolint:gosec // G124: SameSite=None on purpose (see below); Secure and HttpOnly are set, the value is only a flag
				// None, not Lax: an instance on another site than the page (no tracking host) still gets it where the
				// browser allows third-party cookies. Same-site tracking hosts and first-party proxies get it everywhere.
				SameSite: http.SameSiteNoneMode}
			if !on {
				c.Value, c.MaxAge = "", -1
			}
			http.SetCookie(w, c)
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /api/optout", set(true))
	mux.HandleFunc("POST /api/optin", set(false))
	mux.HandleFunc("GET /api/optout", func(w http.ResponseWriter, r *http.Request) {
		optOutCORS(w, r)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if optedOut(r) {
			_, _ = w.Write([]byte(`{"opted_out":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"opted_out":false}`))
	})
}

// optOutCORS lets the tracked page call the opt-out endpoints with credentials (the cookie), which needs its own
// origin echoed instead of "*". The calls are simple requests (POST without body, GET), so there is no preflight.
// Any site may set or read the flag; it only ever stops analytics and reveals nothing else.
func optOutCORS(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	if o := r.Header.Get("Origin"); strings.HasPrefix(o, "http://") || strings.HasPrefix(o, "https://") {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Credentials", "true")
	}
	h.Add("Vary", "Origin")
}
