package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandler(t *testing.T) {
	built := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>app")},
		"favicon.svg":          {Data: []byte("<svg/>")},
		"assets/index-abc.js":  {Data: []byte("console.log(1)")},
		"assets/index-abc.css": {Data: []byte("body{}")},
	}
	tests := []struct {
		name       string
		fsys       fstest.MapFS
		method     string
		path       string
		wantCode   int
		wantBody   string
		wantCache  string
		wantSubstr bool
	}{
		{"not built", fstest.MapFS{"dist/.gitkeep": {}}, "GET", "/", 503, "not built", "", true},
		{"root serves index", built, "GET", "/", 200, "<!doctype html>app", "no-cache", false},
		{"index.html no redirect", built, "GET", "/index.html", 200, "<!doctype html>app", "no-cache", false},
		{"spa fallback", built, "GET", "/sites/1", 200, "<!doctype html>app", "no-cache", false},
		{"directory falls back", built, "GET", "/assets/", 200, "<!doctype html>app", "no-cache", false},
		{"hashed asset immutable", built, "GET", "/assets/index-abc.js", 200, "console.log(1)", "public, max-age=31536000, immutable", false},
		{"missing asset 404", built, "GET", "/assets/gone.js", 404, "not found", "", true},
		{"static file", built, "GET", "/favicon.svg", 200, "<svg/>", "", false},
		{"traversal stays inside", built, "GET", "/../../etc/passwd", 200, "<!doctype html>app", "no-cache", false},
		{"head index", built, "HEAD", "/x", 200, "", "no-cache", false},
		{"post rejected", built, "POST", "/", 405, "Method Not Allowed", "", true},
		{"robots", built, "GET", "/robots.txt", 200, "User-agent: *\nDisallow: /\n", "", false},
		{"unknown well-known", built, "GET", "/.well-known/anything", 404, "not found", "", true},
		{"metrics", built, "GET", "/metrics", 404, "not found", "", true},
		{"pprof", built, "GET", "/debug/pprof/", 404, "not found", "", true},
		{"internal", built, "GET", "/internal", 404, "not found", "", true},
		{"unknown file ext", built, "GET", "/wp-login.php", 404, "not found", "", true},
		{"dotted client route", built, "GET", "/sites/1/pages/example.com", 200, "<!doctype html>app", "no-cache", false},
		{"unknown api path", built, "GET", "/api/v9/nope", 404, "not found", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler(tt.fsys).ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != tt.wantCode {
				t.Fatalf("code = %d, want %d", rec.Code, tt.wantCode)
			}
			body := rec.Body.String()
			if tt.wantSubstr && !strings.Contains(body, tt.wantBody) || !tt.wantSubstr && body != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.wantCache {
				t.Errorf("Cache-Control = %q, want %q", got, tt.wantCache)
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	tracker := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	})
	docs := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src https://unpkg.com/x.js")
	})
	for _, tt := range []struct {
		name, baseURL string
		next          http.Handler
		wantHSTS      bool
		wantCSP       string
	}{
		{"http base url: no hsts", "http://localhost:8080", tracker, false, CSP},
		{"https base url: hsts", "HTTPS://analytics.example.com", tracker, true, CSP},
		{"handler csp wins", "https://a.example", docs, true, "script-src https://unpkg.com/x.js"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			SecurityHeaders(tt.baseURL)(tt.next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/adnek.js", nil))
			h := rec.Header()
			if got := h.Get("Content-Security-Policy"); got != tt.wantCSP {
				t.Errorf("CSP = %q, want %q", got, tt.wantCSP)
			}
			if got := h.Get("Strict-Transport-Security") != ""; got != tt.wantHSTS {
				t.Errorf("HSTS present = %v, want %v", got, tt.wantHSTS)
			}
			for _, k := range []string{"X-Content-Type-Options", "Referrer-Policy", "Permissions-Policy"} {
				if h.Get(k) == "" {
					t.Errorf("%s missing", k)
				}
			}
			// The tracker must stay embeddable cross-origin.
			if h.Get("Cross-Origin-Resource-Policy") != "" {
				t.Error("CORP set: would block cross-origin <script src=/adnek.js>")
			}
		})
	}
	for _, d := range []string{"script-src 'self';", "connect-src 'self'", "frame-ancestors 'none'", "base-uri 'none'", "object-src 'none'"} {
		if !strings.Contains(CSP, d) {
			t.Errorf("CSP lacks %q", d)
		}
	}
	if strings.Contains(strings.Split(strings.Split(CSP, "script-src")[1], ";")[0], "unsafe") {
		t.Error("script-src must not allow unsafe-*")
	}
}

func TestIndexHasNoInlineScript(t *testing.T) {
	// script-src 'self' blocks inline scripts: index.html may only reference external ones.
	b, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(string(b), -1) {
		if !strings.Contains(tag, "src=") {
			t.Errorf("inline script in index.html: %s", tag)
		}
	}
}

func TestHandlerEmbedded(t *testing.T) {
	// The real embed must at least build a working handler (503 or index).
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK && rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestHandlerRobotsHeaderAndSecurityTxt(t *testing.T) {
	built := fstest.MapFS{"index.html": {Data: []byte("app")}}
	for _, p := range []string{"/", "/sites/1", "/robots.txt"} {
		rec := httptest.NewRecorder()
		handler(built).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if got := rec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Errorf("%s X-Robots-Tag = %q", p, got)
		}
	}
	rec := httptest.NewRecorder()
	handler(built).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/security.txt", nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("security.txt code=%d type=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, f := range []string{"Contact: https://", "Expires: 20", "Policy: https://", "Preferred-Languages: en, de"} {
		if !strings.Contains(body, f) {
			t.Errorf("security.txt lacks %q:\n%s", f, body)
		}
	}
}
