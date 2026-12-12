package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func newTestServer() *Server {
	return New("127.0.0.1:0", "127.0.0.1:0", slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	s := newTestServer()
	s.AddReadinessCheck("db", func(context.Context) error { return errors.New("down") })
	rec := get(t, s.handler(), "/healthz")
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 even when not ready", rec.Code)
	}
}

func TestReadyz(t *testing.T) {
	ok := func(context.Context) error { return nil }
	fail := func(context.Context) error { return errors.New("dial tcp 10.0.0.5:5432: refused") }
	hang := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

	tests := []struct {
		name       string
		checks     map[string]Check
		wantCode   int
		wantStatus string
		wantChecks map[string]string
	}{
		{"no checks", nil, 200, "ok", map[string]string{}},
		{"all ok", map[string]Check{"pg": ok, "ch": ok}, 200, "ok", map[string]string{"pg": "ok", "ch": "ok"}},
		{"one fails", map[string]Check{"pg": ok, "ch": fail}, 503, "fail", map[string]string{"pg": "ok", "ch": "fail"}},
		{"timeout", map[string]Check{"nats": hang}, 503, "fail", map[string]string{"nats": "fail"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestServer()
			for n, c := range tt.checks {
				s.AddReadinessCheck(n, c)
			}
			rec := get(t, s.handler(), "/readyz")
			if rec.Code != tt.wantCode {
				t.Errorf("code = %d, want %d", rec.Code, tt.wantCode)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("content-type = %q", ct)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.5") {
				t.Errorf("body leaks check error: %s", rec.Body)
			}
			var got readyResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body, err)
			}
			if got.Status != tt.wantStatus || len(got.Checks) != len(tt.wantChecks) {
				t.Fatalf("got %+v, want status %q checks %v", got, tt.wantStatus, tt.wantChecks)
			}
			for k, v := range tt.wantChecks {
				if got.Checks[k] != v {
					t.Errorf("checks[%q] = %q, want %q", k, got.Checks[k], v)
				}
			}
		})
	}
}

func TestMetricsAndPanicRecovery(t *testing.T) {
	s := newTestServer()
	s.Mux().HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })
	h := s.handler()

	if rec := get(t, h, "/boom"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic: code = %d, want 500", rec.Code)
	}

	if rec := get(t, h, "/metrics"); rec.Code != http.StatusNotFound {
		t.Fatalf("metrics on the public port: code = %d, want 404", rec.Code)
	}
	rec := get(t, promhttp.Handler(), "/metrics") // served on the metrics port by Run
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics: code = %d", rec.Code)
	}
	want := `adnek_http_request_duration_seconds_count{code="500",method="GET",route="GET /boom"} 1`
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("metrics missing %s", want)
	}
}

func TestAbortHandlerPropagates(t *testing.T) {
	s := newTestServer()
	s.Mux().HandleFunc("GET /abort", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	defer func() {
		if err, _ := recover().(error); !errors.Is(err, http.ErrAbortHandler) {
			t.Errorf("recovered %v, want http.ErrAbortHandler re-panicked", err)
		}
	}()
	get(t, s.handler(), "/abort")
}

func TestRunGracefulShutdown(t *testing.T) {
	s := newTestServer()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx, time.Second) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestRunListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := New("127.0.0.1:0", ln.Addr().String(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.Run(context.Background(), time.Second); err == nil {
		t.Fatal("Run on a busy port returned nil")
	}
}
