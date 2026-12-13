// Package web embeds the built single-page app (web/dist) and serves it.
package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the SPA: existing files from dist (hashed assets cached for a
// year), every other path falls back to index.html so client-side routing works.
// If the UI was not built, it answers 503 with a hint.
func Handler() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // unreachable: "dist" is a literal embedded directory
	}
	return handler(sub)
}

// CSP is the Content-Security-Policy of the UI. Scripts only from the own origin (the theme pre-paint script is
// the external /theme-init.js, not inline). style-src needs 'unsafe-inline': Radix dialogs inject a <style>
// element for scroll locking and ECharts tooltips render HTML with style attributes; neither can carry a
// nonce from a static index.html. Scripts stay locked down, so injected markup cannot execute code. frame-src: the
// heatmap overlay frames a page of the website (any https host, or a local one in development); the UI sends it data
// only after checking its origin against the site's hosts (docs/tracking/heatmaps.md#security).
const CSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; frame-src 'self' https: http://localhost:* http://127.0.0.1:*; object-src 'none'; base-uri 'none'; " +
	"frame-ancestors 'none'; form-action 'self'"

// SecurityHeaders sets browser security headers on every response of the main port (UI, REST, MCP, tracker).
// A handler that sets its own Content-Security-Policy (the /api/docs page loads its renderer from a CDN)
// overrides the default, because these headers are written before the handler runs. Nothing here
// restricts cross-origin use of /adnek.js or /api/event: their CORS headers are untouched and no
// Cross-Origin-Resource-Policy is sent. HSTS is only sent when baseURL is https, so a plain-HTTP
// install (localhost, behind a TLS proxy that sets its own HSTS) never pins itself to HTTPS.
func SecurityHeaders(baseURL string) func(http.Handler) http.Handler {
	hsts := strings.HasPrefix(strings.ToLower(baseURL), "https://")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", CSP)
			h.Set("X-Content-Type-Options", "nosniff")
			// same-origin, not no-referrer: no-referrer would turn the Origin header of same-origin POSTs into "null".
			h.Set("Referrer-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
			if hsts {
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func handler(fsys fs.FS) http.Handler {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Unknown API paths stay a 404 even without a UI build; only app routes report the missing build.
			if isAPIPath(r.URL.Path) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "adnek UI not built: run `pnpm --filter @adnek/web build`", http.StatusServiceUnavailable)
		})
	}
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		// Unknown API paths must not masquerade as the SPA (clients expect JSON, not HTML).
		if isAPIPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		if name != "" && name != "index.html" {
			if st, err := fs.Stat(fsys, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		// A missing hashed chunk (stale tab after a deploy) is a 404, not HTML with 200.
		if strings.HasPrefix(name, "assets/") {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodGet {
			_, _ = w.Write(index)
		}
	})
}

// isAPIPath reports whether p is under /api: such paths never fall back to the SPA.
func isAPIPath(p string) bool {
	name := strings.TrimPrefix(path.Clean("/"+p), "/")
	return name == "api" || strings.HasPrefix(name, "api/")
}
