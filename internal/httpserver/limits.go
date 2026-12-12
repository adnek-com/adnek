package httpserver

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// DefaultReadTimeout bounds reading request headers and body on the main port (ADNEK_HTTP_READ_TIMEOUT).
const DefaultReadTimeout = 15 * time.Second

// bodyDeadline bounds reading a request body, including net/http's discard of an unread body after the handler
// (401s, 405s, /healthz, the SPA, ...), so slow clients cannot hold connections open. Requests without a body need
// nothing (ReadHeaderTimeout bounds the headers). net/http clears the deadline itself once the body is fully read
// (connReader.startBackgroundRead), so /live and MCP responses still stream as long as they need
// (TestStreamsOutliveReadTimeout).
func (s *Server) bodyDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength != 0 { // -1: chunked or unknown length
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.readTimeout))
		}
		next.ServeHTTP(w, r)
	})
}

// readyCacheTTL is how long a /readyz result is served before the checks run again.
const readyCacheTTL = 2 * time.Second

// readyCache shares one readiness result between callers for readyCacheTTL; concurrent callers wait for the one
// running check (single flight), so public /readyz requests cannot hammer the backends.
type readyCache struct {
	mu   sync.Mutex
	at   time.Time
	resp readyResponse
}

func (c *readyCache) get(ctx context.Context, run func(context.Context) readyResponse) readyResponse {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < readyCacheTTL {
		return c.resp
	}
	c.resp, c.at = run(context.WithoutCancel(ctx)), time.Now() // a caller going away must not fail the shared result
	return c.resp
}
