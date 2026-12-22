package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/adnek-com/adnek/internal/queue"
)

// With embedded NATS `adnek dead-letters --show/--purge` goes through the internal port; only loopback callers are
// served, since the port has no authentication (ARCH-3).
func TestDeadLetterHandler(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	inproc, shutdown, err := queue.StartEmbedded(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown()
	nc, js, err := queue.Connect("", log, inproc)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := queue.EnsureStream(ctx, js, 1, time.Hour, queue.DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	msg := nats.NewMsg("adnek.dead.1")
	msg.Data = []byte(`{}`)
	if _, err := js.PublishMsg(ctx, msg); err != nil {
		t.Fatal(err)
	}
	h := deadLetterHandler(js)
	call := func(method, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/internal/dead-letters", nil)
		r.RemoteAddr = remote
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := call(http.MethodDelete, "10.0.0.5:4000"); w.Code != http.StatusForbidden {
		t.Fatalf("DELETE from the network: %d, want 403", w.Code)
	}
	if w := call(http.MethodGet, "127.0.0.1:4000"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"Subject":"adnek.dead.1"`) {
		t.Fatalf("GET: %d %s", w.Code, w.Body)
	}
	if w := call(http.MethodDelete, "[::1]:4000"); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"purged":1}` {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	if n, err := queue.DeadLetters(ctx, js); err != nil || n != 0 {
		t.Errorf("dead letters after purge = %d, %v; want 0", n, err)
	}
}
