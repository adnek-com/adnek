package observability

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func TestNewLogger(t *testing.T) {
	tests := []struct {
		level, format string
		wantErr       bool
		wantDebug     bool
		wantPrefix    string
	}{
		{"debug", "json", false, true, "{"},
		{"info", "text", false, false, "time="},
		{"WARN", "json", false, false, "{"},
		{"error", "text", false, false, "time="},
		{"verbose", "json", true, false, ""},
		{"info", "xml", true, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.level+"/"+tt.format, func(t *testing.T) {
			var buf bytes.Buffer
			log, err := NewLogger(tt.level, tt.format, &buf)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			log.Debug("d")
			if got := buf.Len() > 0; got != tt.wantDebug {
				t.Errorf("debug logged = %v, want %v", got, tt.wantDebug)
			}
			log.Error("e")
			if !strings.HasPrefix(buf.String(), tt.wantPrefix) {
				t.Errorf("output %q, want prefix %q", buf.String(), tt.wantPrefix)
			}
		})
	}
}

func TestHTTPMiddleware(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusTeapot)
	})
	mux.HandleFunc("GET /stream", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Error("wrapped writer does not implement http.Flusher")
		}
		_, _ = io.WriteString(w, "x")
	})
	h := HTTPMiddleware(log)(mux)

	for _, target := range []string{"/items/42?secret=s3cr3t", "/stream", "/nope"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.RemoteAddr = "203.0.113.7:1234"
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	rec := httptest.NewRecorder()
	promhttp.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, want := range []string{
		`adnek_http_request_duration_seconds_count{code="418",method="GET",route="GET /items/{id}"} 1`,
		`adnek_http_request_duration_seconds_count{code="200",method="GET",route="GET /stream"} 1`,
		`adnek_http_request_duration_seconds_count{code="404",method="GET",route="unmatched"} 1`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("metrics missing %s", want)
		}
	}

	out := logs.String()
	if strings.Count(out, `"msg":"http request"`) != 3 {
		t.Errorf("want 3 request log lines, got:\n%s", out)
	}
	for _, leak := range []string{"203.0.113.7", "s3cr3t"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q:\n%s", leak, out)
		}
	}
}

// Token-bearing SPA routes are logged without the token (L8).
func TestLogPathRedactsTokens(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := HTTPMiddleware(log)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, p := range []string{"/invite/SECRET1", "/reset-password/SECRET2", "/verify-email/SECRET3", "/setup/SECRET4", "/x;token=SECRET5?token=SECRET6"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if strings.Contains(buf.String(), "SECRET") {
		t.Errorf("log leaks a token: %s", buf.String())
	}
	for p, want := range map[string]string{"/invite/abc": "/invite/[redacted]", "/invitex": "/invitex", "/setup": "/setup", "/api/v1/query": "/api/v1/query", "/oauth/token": "/oauth/token"} {
		if got := logPath(httptest.NewRequest(http.MethodGet, p, nil)); got != want {
			t.Errorf("logPath(%q) = %q, want %q", p, got, want)
		}
	}
}

// API routes with a {token} wildcard (invitations, public dashboards, share links, store endpoints) are logged
// without the token (ARCH-10).
func TestLogPathRedactsRouteTokens(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	mux := http.NewServeMux()
	for _, p := range []string{"GET /api/v1/invitations/{token}/accept", "GET /share/d/{token}", "POST /api/v1/store/{store}/{token}"} {
		mux.HandleFunc(p, func(http.ResponseWriter, *http.Request) {})
	}
	h := HTTPMiddleware(log)(mux)
	for _, r := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/v1/invitations/SECRET1/accept", nil),
		httptest.NewRequest(http.MethodGet, "/share/d/SECRET2", nil),
		httptest.NewRequest(http.MethodPost, "/api/v1/store/apple/SECRET3", nil),
	} {
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	if out := buf.String(); strings.Contains(out, "SECRET") || !strings.Contains(out, "/api/v1/invitations/[redacted]/accept") {
		t.Errorf("log leaks a token or lost the path: %s", out)
	}
}
