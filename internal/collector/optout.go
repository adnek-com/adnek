package collector

import (
	"net/http"
	"strconv"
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

// earlyDrop is the gate every browser endpoint (/api/event, /api/rec, /matomo.php) passes before it reads the body:
// the reason to drop the request, or "". bots: the request's own user agent is checked for bots (bots.go); not on
// /matomo.php, whose ua parameter may name another client. Ingest token requests (backends) skip it.
func earlyDrop(r *http.Request, bots bool) string {
	if bots {
		if reason := botReason(r.UserAgent()); reason != "" {
			return reason
		}
	}
	if optedOut(r) {
		return "optout"
	}
	return ""
}

// dropMetric is the reason label of adnek_collector_dropped_total: every bot_<kind> reason counts as bot.
func dropMetric(reason string) string {
	if strings.HasPrefix(reason, "bot_") {
		return "bot"
	}
	return reason
}

// optOutRoutes mounts POST /api/optout and /api/optin (set or delete the cookie, 204) and GET /api/optout
// ({"opted_out": bool}, for an opt-out widget's state).
func (c *Collector) optOutRoutes(mux *http.ServeMux) {
	set := func(on bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			optOutCORS(w, r)
			if !on && !c.optInAllowed(r) {
				problem(w, http.StatusForbidden, "Forbidden", "opt in from a page of the website: ?site= and its Origin")
				return
			}
			ck := &http.Cookie{Name: optOutCookie, Value: "1", Path: "/", MaxAge: optOutMaxAge, HttpOnly: true, Secure: true, //nolint:gosec // G124: SameSite=None on purpose (see below); Secure and HttpOnly are set, the value is only a flag
				// None, not Lax: an instance on another site than the page (no tracking host) still gets it where the
				// browser allows third-party cookies. Same-site tracking hosts and first-party proxies get it everywhere.
				SameSite: http.SameSiteNoneMode}
			if !on {
				ck.Value, ck.MaxAge = "", -1
			}
			http.SetCookie(w, ck)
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

// optInAllowed reports whether an opt-in comes from a page of a website tracked here: ?site= names a known site and
// the request's Origin is one of its hosts. Opting out stays open to any page (it only stops analytics); opting in
// from anywhere would let any page, or a cross-site form post, revive tracking against the visitor's objection.
// ponytail: the cookie is per tracking host, so on a host shared by several orgs one org's page can still opt a
// visitor back in for all of them; scope the cookie per org if shared hosts need that.
func (c *Collector) optInAllowed(r *http.Request) bool {
	id, err := strconv.ParseUint(r.URL.Query().Get("site"), 10, 32)
	if err != nil {
		return false
	}
	site, ok := c.o.Sites.Lookup(r.Context(), uint32(id))
	o := r.Header.Get("Origin")
	return ok && (strings.HasPrefix(o, "https://") || strings.HasPrefix(o, "http://")) && hostAllowed(site, o)
}

// optOutCORS lets the tracked page call the opt-out endpoints with credentials (the cookie), which needs its own
// origin echoed instead of "*". The calls are simple requests (POST without body, GET), so there is no preflight.
// Any site may set or read the flag (opting in needs a page of the website, optInAllowed); it only ever stops
// analytics and reveals nothing else.
func optOutCORS(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	if o := r.Header.Get("Origin"); strings.HasPrefix(o, "http://") || strings.HasPrefix(o, "https://") {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Credentials", "true")
	}
	h.Add("Vary", "Origin")
}
