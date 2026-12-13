package collector

import "net/http"

// aliases are neutral names of the tracker paths (docs/tracking/first-party.md#neutral-paths): filter lists match
// names like adnek.js and /api/event, so the snippet of a website with a tracking host uses these. The opt-out
// paths follow from the endpoint: the tracker posts them next to it (/e → /optout, /optin).
var aliases = map[string]string{
	"/a.js":        "/adnek.js",
	"/a-ext.js":    "/adnek-ext.js",
	"/a-hm.js":     "/adnek-hm.js",
	"/a-rec.js":    "/adnek-rec.js",
	"/a-errors.js": "/adnek-errors.js",
	"/r":           "/api/rec",
	"/e":           "/api/event",
	"/optout":      "/api/optout",
	"/optin":       "/api/optin",
}

// aliasRoutes serves each alias as its target: the request is dispatched again on mux with the target path, so
// methods, CORS and the 405 answers are the target's.
func aliasRoutes(mux *http.ServeMux) {
	for alias, target := range aliases {
		mux.HandleFunc(alias, func(w http.ResponseWriter, r *http.Request) {
			r2 := r.Clone(r.Context())
			r2.URL.Path, r2.URL.RawPath = target, ""
			mux.ServeHTTP(w, r2)
		})
	}
}
