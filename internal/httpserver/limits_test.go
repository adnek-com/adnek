package httpserver

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// serve runs s's main handler on a real listener (deadlines need a real connection).
func serve(t *testing.T, s *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := s.newHTTPServer("", s.handler())
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// slowClient sends head, then one byte every 50 ms, and returns how long the server kept the connection open.
func slowClient(t *testing.T, addr, head string, limit time.Duration) time.Duration {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	if _, err := io.WriteString(c, head); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, c); close(closed) }()
	for time.Since(start) < limit {
		select {
		case <-closed:
			return time.Since(start)
		case <-time.After(50 * time.Millisecond):
			_, _ = c.Write([]byte(" "))
		}
	}
	return time.Since(start)
}

// A client trickling a body (or headers) is cut off after the read timeout on every route, also where the handler
// never reads the body (H2).
func TestSlowClientsAreCut(t *testing.T) {
	s := newTestServer()
	s.SetReadTimeout(300 * time.Millisecond)
	s.Mux().HandleFunc("POST /api/v1/query", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized) // like the auth middleware: body never read
	})
	s.Mux().HandleFunc("POST /read", func(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(r.Body) })
	addr := serve(t, s)
	for _, head := range []string{
		"POST /healthz HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"POST /api/v1/query HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"POST /nonexistent HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\n",
		"POST /read HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n1000\r\n",
		"GET /healthz HTTP/1.1\r\nHost: x\r\nX-Slow: ", // headers never end
	} {
		if d := slowClient(t, addr, head, 3*time.Second); d > 1500*time.Millisecond {
			t.Errorf("%q: connection open for %v, want cut after ~300ms", strings.SplitN(head, "\r\n", 2)[0], d)
		}
	}
}

// Once the body is read, the deadline is lifted: streamed responses outlive the read timeout, with and without a
// request body, and their context is not cancelled.
func TestStreamsOutliveReadTimeout(t *testing.T) {
	old := writeIdle
	writeIdle = 50 * time.Millisecond // shorter than the pauses between ticks: the deadline applies per write
	t.Cleanup(func() { writeIdle = old })
	s := newTestServer()
	s.SetReadTimeout(200 * time.Millisecond)
	stream := func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		for i := range 8 { // 800 ms = 4 read timeouts
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			_, _ = fmt.Fprintf(w, "tick %d\n", i)
			_ = http.NewResponseController(w).Flush()
		}
	}
	s.Mux().HandleFunc("GET /live", stream)
	s.Mux().HandleFunc("POST /mcp", stream)
	addr := serve(t, s)
	for _, req := range []func() (*http.Request, error){
		func() (*http.Request, error) { return http.NewRequest(http.MethodGet, "http://"+addr+"/live", nil) },
		func() (*http.Request, error) {
			return http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{"jsonrpc":"2.0"}`))
		},
	} {
		r, _ := req()
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			n++
		}
		_ = resp.Body.Close()
		if n != 8 {
			t.Errorf("%s %s: %d ticks, want 8", r.Method, r.URL.Path, n)
		}
	}
}

// /readyz runs the checks at most once per readyCacheTTL, however many callers (L5).
func TestReadyzCached(t *testing.T) {
	s := newTestServer()
	var calls atomic.Int32
	s.AddReadinessCheck("pg", func(context.Context) error { calls.Add(1); return nil })
	h := s.handler()
	for range 20 {
		if rec := get(t, h, "/readyz"); rec.Code != http.StatusOK {
			t.Fatalf("code %d", rec.Code)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("checks ran %d times, want 1", n)
	}
	s.ready.at = time.Now().Add(-readyCacheTTL)
	get(t, h, "/readyz")
	if n := calls.Load(); n != 2 {
		t.Errorf("checks ran %d times after expiry, want 2", n)
	}
}

// A client that stops reading a large response loses the connection after writeIdle instead of holding the
// handler forever (EDGE-5).
func TestSlowReaderCut(t *testing.T) {
	old := writeIdle
	writeIdle = 200 * time.Millisecond
	t.Cleanup(func() { writeIdle = old })
	s := newTestServer()
	done := make(chan error, 1)
	s.Mux().HandleFunc("GET /big", func(w http.ResponseWriter, _ *http.Request) {
		chunk := make([]byte, 64<<10)
		for range 1 << 12 { // 256 MiB, far more than the socket buffers hold
			if _, err := w.Write(chunk); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	})
	c, err := net.Dial("tcp", serve(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET /big HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select { // never read
	case err := <-done:
		if err == nil {
			t.Fatal("the whole response was written to a client that reads nothing")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the handler is still blocked on a client that stopped reading")
	}
}

// A handler that sets its own, shorter write deadline keeps it: writes do not push it out to writeIdle (EDGE-5,
// the /live slow-reader cutoff).
func TestHandlerWriteDeadlineKept(t *testing.T) {
	old := writeIdle
	writeIdle = 30 * time.Second
	t.Cleanup(func() { writeIdle = old })
	s := newTestServer()
	took := make(chan time.Duration, 1)
	s.Mux().HandleFunc("GET /live", func(w http.ResponseWriter, _ *http.Request) {
		start := time.Now()
		_ = http.NewResponseController(w).SetWriteDeadline(start.Add(200 * time.Millisecond))
		chunk := make([]byte, 64<<10)
		for time.Since(start) < 10*time.Second {
			if _, err := w.Write(chunk); err != nil {
				break
			}
		}
		took <- time.Since(start)
	})
	c, err := net.Dial("tcp", serve(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, "GET /live HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	// The client never reads: the writes block once the socket buffers are full.
	if d := <-took; d > 3*time.Second {
		t.Errorf("writes to a client that does not read failed after %v, want ~200ms (the handler's deadline)", d)
	}
}
