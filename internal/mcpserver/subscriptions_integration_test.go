//go:build integration

package mcpserver

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/queue"
)

// TestSubscriptionAcrossReplicas: a change audited on one replica (A) reaches a subscriptions/listen stream on another
// (B) over NATS, as internal/app wires it: audit.Writer.Changed publishes what ChangesState accepts.
func TestSubscriptionAcrossReplicas(t *testing.T) {
	old := notifyDelay
	notifyDelay = 50 * time.Millisecond
	t.Cleanup(func() { notifyDelay = old })
	inproc, shutdown, err := queue.StartEmbedded(t.TempDir(), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(shutdown)
	replica := func() (*queue.StateChanges, string) {
		nc, _, err := queue.Connect("", slog.Default(), inproc)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(nc.Close)
		ch := queue.NewStateChanges(nc, slog.Default())
		o := resourceOptions(&auditSink{})
		o.Changes = ch
		srv := httptest.NewServer(Handler(o))
		t.Cleanup(srv.Close)
		return ch, srv.URL
	}
	a, _ := replica()
	_, urlB := replica()
	w := &audit.Writer{Store: &auditSink{}, Changed: func(e audit.Event) {
		if ChangesState(e.Action) {
			a.Publish(e.OrgID, e.SiteID, e.Action)
		}
	}}

	stream := listenStream(t, t.Context(), urlB, "admin", "adnek://sites/1/state")
	if m, _ := nextMsg(t, stream, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("no acknowledgment: %v", m)
	}
	w.Write(context.Background(), audit.Event{OrgID: 1, Action: "mcp.tool_called"}) // a read: no notification
	w.Write(context.Background(), audit.Event{OrgID: 1, SiteID: 1, Action: "site.privacy_changed"})
	m, _ := nextMsg(t, stream, 5*time.Second)
	if m == nil || m["method"] != "notifications/resources/updated" || m["params"].(map[string]any)["uri"] != "adnek://sites/1/state" {
		t.Fatalf("replica B got %v", m)
	}
	if m, _ := nextMsg(t, stream, 300*time.Millisecond); m != nil {
		t.Errorf("more than one notification: %v", m)
	}
}
