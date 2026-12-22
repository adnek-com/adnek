// Package observability provides the process logger and HTTP request metrics.
package observability

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// NewLogger builds a slog.Logger writing to w. level is debug|info|warn|error,
// format is json|text.
func NewLogger(level, format string, w io.Writer) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("log level %q: %w", level, err)
	}
	opts := &slog.HandlerOptions{Level: lvl}
	switch format {
	case "json":
		return slog.New(slog.NewJSONHandler(w, opts)), nil
	case "text":
		return slog.New(slog.NewTextHandler(w, opts)), nil
	default:
		return nil, fmt.Errorf("log format %q: want json or text", format)
	}
}

// requestDuration is package-level so HTTPMiddleware can be built more than
// once without a duplicate-registration panic.
var requestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "adnek_http_request_duration_seconds",
	Help:    "HTTP request duration by method, matched route pattern and status code.",
	Buckets: prometheus.DefBuckets,
}, []string{"method", "route", "code"})

// HTTPMiddleware records adnek_http_request_duration_seconds and logs each
// request at debug level. It must wrap an http.ServeMux so r.Pattern is set.
// Client IPs, query strings and headers are never logged.
func HTTPMiddleware(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w}
			defer func() {
				// Runs even when a handler panics past us, so the request is still counted.
				code := rec.code
				if code == 0 {
					code = http.StatusOK
				}
				route := r.Pattern // set in place by ServeMux after routing
				if route == "" {
					route = "unmatched" // keeps label cardinality bounded for 404 scans
				}
				d := time.Since(start)
				requestDuration.WithLabelValues(r.Method, route, strconv.Itoa(code)).Observe(d.Seconds())
				log.LogAttrs(r.Context(), slog.LevelDebug, "http request",
					slog.String("method", r.Method),
					slog.String("route", route),
					slog.String("path", logPath(r)),
					slog.Int("code", code),
					slog.Duration("duration", d),
				)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// secretPaths are SPA routes whose path carries a one-time token (invitation, password reset, email verification,
// setup); logPath keeps only the prefix.
var secretPaths = []string{"/invite", "/reset-password", "/verify-email", "/setup"}

// logPath is the request path as logged: the {token} segment of a route (invitations, share links, store
// endpoints) is redacted, token-bearing SPA routes are cut to their prefix. Query strings are never logged.
func logPath(r *http.Request) string {
	p := r.URL.Path
	if t := r.PathValue("token"); t != "" { // set in place by ServeMux, like r.Pattern
		return strings.Replace(p, "/"+t, "/[redacted]", 1)
	}
	for _, pre := range secretPaths {
		if rest, ok := strings.CutPrefix(p, pre); ok && rest != "" && (rest[0] == '/' || rest[0] == '?') {
			return pre + "/[redacted]"
		}
	}
	if strings.Contains(strings.ToLower(p), "token=") { // e.g. ;token= matrix parameters
		return "[redacted]"
	}
	return p
}

// statusRecorder captures the response status code.
// ponytail: forwards Flush (needed for SSE/MCP streaming) and Unwrap for
// http.ResponseController; add Hijack if websockets are ever served.
type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.code == 0 && code >= 200 { // 1xx are informational, the final status follows
		s.code = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.code == 0 {
		s.code = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Flush() {
	if s.code == 0 {
		s.code = http.StatusOK
	}
	_ = http.NewResponseController(s.ResponseWriter).Flush()
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
