// Package httpserver runs adnek's HTTP port (role routes mounted by the app plus
// /healthz and /readyz, with metrics, logging, panic recovery and host separation) and a separate
// metrics port serving /metrics and internal endpoints, so the public ingress can never expose them.
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/observability"
)

// checkTimeout bounds each readiness check.
const checkTimeout = 2 * time.Second

// Check reports whether a dependency is ready (nil error = ready). It must
// return promptly once ctx is done.
type Check func(ctx context.Context) error

// Server is the process-wide HTTP server.
type Server struct {
	addr        string
	metricsAddr string
	log         *slog.Logger
	mux         *http.ServeMux
	checks      map[string]Check
	wrap        func(http.Handler) http.Handler
	readTimeout time.Duration // headers and body (see bodyDeadline)
	ready       readyCache
	hosts       *HostPolicy    // nil: every host serves every route
	internal    *http.ServeMux // the metrics port: /metrics and internal endpoints
	instanceID  string
	probeKey    []byte // nil: /healthz sends instanceID to every request
}

// New creates a Server listening on addr, and on metricsAddr for GET /metrics
// (empty metricsAddr disables metrics serving), once Run is called.
func New(addr, metricsAddr string, log *slog.Logger) *Server {
	s := &Server{addr: addr, metricsAddr: metricsAddr, log: log, mux: http.NewServeMux(), checks: map[string]Check{},
		readTimeout: DefaultReadTimeout, internal: http.NewServeMux()}
	s.internal.Handle("GET /metrics", promhttp.Handler())
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if s.instanceID != "" && (s.probeKey == nil || auth.ValidInstanceProbe(s.probeKey, r.Header.Get(auth.ProbeHeader), time.Now())) {
			w.Header().Set("adnek-Instance", s.instanceID)
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.HandleFunc("GET /readyz", s.readyz)
	return s
}

// Mux returns the router the app mounts role routes on.
func (s *Server) Mux() *http.ServeMux { return s.mux }

// Use wraps every route of the main port (not /metrics) in mw, e.g. security headers. Call it before Run.
func (s *Server) Use(mw func(http.Handler) http.Handler) { s.wrap = mw }

// SetReadTimeout sets how long a client may take to send request headers and body (d <= 0 keeps the default).
// Call it before Run.
func (s *Server) SetReadTimeout(d time.Duration) {
	if d > 0 {
		s.readTimeout = d
	}
}

// SetInstanceID makes /healthz send the adnek-Instance header (config.Config.InstanceID): with a probeKey only to
// requests carrying a valid auth.InstanceProbe (the tracking host check), else to every request. Call it before Run.
func (s *Server) SetInstanceID(id string, probeKey []byte) { s.instanceID, s.probeKey = id, probeKey }

// SetHostPolicy separates admin and tracking hosts on the main port (hosts.go). Call it before Run.
func (s *Server) SetHostPolicy(p HostPolicy) { s.hosts = &p }

// HandleInternal mounts h on the metrics port, which is never routed publicly (e.g. Caddy's on-demand TLS ask
// endpoint). Call it before Run; without a metrics address it is not served.
func (s *Server) HandleInternal(pattern string, h http.Handler) { s.internal.Handle(pattern, h) }

// AddReadinessCheck registers a check run by /readyz. Call it before Run;
// it is not safe for concurrent use with serving requests.
func (s *Server) AddReadinessCheck(name string, c Check) { s.checks[name] = c }

// Run serves until ctx is done, then shuts down gracefully, waiting at most
// shutdownTimeout for in-flight requests.
func (s *Server) Run(ctx context.Context, shutdownTimeout time.Duration) error {
	servers := []*http.Server{s.newHTTPServer(s.addr, s.handler())}
	if s.metricsAddr != "" {
		servers = append(servers, s.newHTTPServer(s.metricsAddr, s.internal))
	}

	errc := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { errc <- srv.ListenAndServe() }()
		s.log.Info("http server listening", "addr", srv.Addr)
	}

	select {
	case err := <-errc:
		for _, srv := range servers {
			_ = srv.Close()
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	s.log.Info("http server shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	var errs []error
	for _, srv := range servers {
		if err := srv.Shutdown(sctx); err != nil {
			errs = append(errs, fmt.Errorf("http shutdown %s: %w", srv.Addr, err))
		}
	}
	for range servers {
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			errs = append(errs, fmt.Errorf("http server: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (s *Server) newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: s.readTimeout,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
		// No ReadTimeout/WriteTimeout because MCP and /live stream long-lived SSE
		// responses and an expired read deadline cancels the request context.
		// bodyDeadline bounds request bodies instead and lifts the deadline at EOF; writeDeadline bounds each write.
	}
}

// handler is the full middleware chain. Recovery sits inside the metrics
// middleware so panics are counted as 500 with their route.
func (s *Server) handler() http.Handler {
	var h http.Handler = s.mux
	if s.wrap != nil {
		h = s.wrap(h)
	}
	if s.hosts != nil {
		h = s.hosts.middleware(h)
	}
	return writeDeadline(s.bodyDeadline(observability.HTTPMiddleware(s.log)(s.recoverPanics(h))))
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v) // deliberate abort: let net/http drop the connection quietly
			}
			s.log.Error("http handler panic", "route", r.Pattern, "panic", v, "stack", string(debug.Stack()))
			// If the handler already wrote headers this only logs a superfluous WriteHeader.
			http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		}()
		next.ServeHTTP(w, r)
	})
}

type readyResponse struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

// readyz serves the checks' result, computed at most once per readyCacheTTL (see readyCache).
// Failure details are logged, not returned: /readyz is reachable from the
// public ingress and error strings can reveal internal hosts.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	resp := s.ready.get(r.Context(), s.runChecks)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if resp.Status != "ok" {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// runChecks runs all checks concurrently, each with its own timeout.
func (s *Server) runChecks(ctx context.Context) readyResponse {
	resp := readyResponse{Status: "ok", Checks: make(map[string]string, len(s.checks))}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for name, check := range s.checks {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			err := check(ctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				s.log.Warn("readiness check failed", "check", name, "err", err)
				resp.Status = "fail"
				resp.Checks[name] = "fail"
				return
			}
			resp.Checks[name] = "ok"
		})
	}
	wg.Wait()
	return resp
}
