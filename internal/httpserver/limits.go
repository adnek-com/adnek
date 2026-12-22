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

// writeIdle is how long one write of a response may block: a client that stops reading (slow read) loses the
// connection instead of pinning a goroutine and its buffers. It applies per write, not per response, so streams
// (/live, /mcp) and long downloads keep running as long as the client keeps reading.
var writeIdle = time.Minute

// writeDeadline moves the connection's write deadline writeIdle ahead before every write and flush of a response,
// and once more when the handler returns (net/http flushes the rest of the response after that).
func writeDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dw := &deadlineWriter{ResponseWriter: w, rc: http.NewResponseController(w)}
		dw.extend()
		defer dw.extend()
		next.ServeHTTP(dw, r)
	})
}

type deadlineWriter struct {
	http.ResponseWriter
	rc    *http.ResponseController
	owned bool // the handler set its own write deadline: writes leave it alone
}

func (d *deadlineWriter) extend() { _ = d.rc.SetWriteDeadline(time.Now().Add(writeIdle)) }

// SetWriteDeadline hands the write deadline to the handler (http.ResponseController finds this method before
// Unwrap), so a shorter one of its own (/live) is not pushed out by the next write. The zero time hands it back.
func (d *deadlineWriter) SetWriteDeadline(t time.Time) error {
	if d.owned = !t.IsZero(); !d.owned {
		t = time.Now().Add(writeIdle)
	}
	return d.rc.SetWriteDeadline(t)
}

func (d *deadlineWriter) Write(b []byte) (int, error) {
	if !d.owned {
		d.extend()
	}
	return d.ResponseWriter.Write(b)
}

func (d *deadlineWriter) Flush() {
	if !d.owned {
		d.extend()
	}
	_ = d.rc.Flush()
}

func (d *deadlineWriter) Unwrap() http.ResponseWriter { return d.ResponseWriter }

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
