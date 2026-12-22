package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// fakeFeed is an in-process ChangeFeed.
type fakeFeed struct {
	mu  sync.Mutex
	fns []func(uint32, uint32, string)
}

func (f *fakeFeed) Subscribe(fn func(uint32, uint32, string)) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fns = append(f.fns, fn)
	return func() {}, nil
}

func (f *fakeFeed) publish(org, site uint32, action string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, fn := range f.fns {
		fn(org, site, action)
	}
}

// revocable answers the resource tokens, and "revocable" (the admin) until revoked is set.
type revocable struct {
	resourceVerifier
	revoked *atomic.Bool
}

func (v revocable) VerifyToken(ctx context.Context, tok string) (authz.Principal, error) {
	if tok == "revocable" {
		if v.revoked.Load() {
			return authz.Principal{}, iam.ErrUnauthenticated
		}
		tok = "admin"
	}
	return v.resourceVerifier.VerifyToken(ctx, tok)
}

// listenStream opens a raw 2026-07-28 subscriptions/listen POST for uris and returns its JSON-RPC messages; the channel
// closes when the server ends the stream.
func listenStream(t *testing.T, ctx context.Context, url, tok string, uris ...string) <-chan map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "subscriptions/listen", "params": map[string]any{
		"_meta": map[string]any{mcp.MetaKeyProtocolVersion: "2026-07-28", mcp.MetaKeyClientInfo: map[string]any{"name": "t", "version": "1"},
			mcp.MetaKeyClientCapabilities: map[string]any{}},
		"notifications": map[string]any{"resourceSubscriptions": uris}}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	out := make(chan map[string]any, 16)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK { // a protocol-level error (400 invalid params, 404 method not found) carries its JSON-RPC response
			m := map[string]any{}
			_ = json.NewDecoder(resp.Body).Decode(&m)
			m["status"] = resp.StatusCode
			out <- m
			return
		}
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") && !strings.HasPrefix(line, "{") {
				continue
			}
			var m map[string]any
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m) == nil {
				out <- m
			}
		}
	}()
	return out
}

func nextMsg(t *testing.T, ch <-chan map[string]any, within time.Duration) (map[string]any, bool) {
	t.Helper()
	select {
	case m, ok := <-ch:
		return m, ok
	case <-time.After(within):
		return nil, true
	}
}

func subServer(t *testing.T, feed *fakeFeed, revoked *atomic.Bool) (*httptest.Server, *auditSink) {
	sink := &auditSink{}
	o := resourceOptions(sink)
	o.Changes = feed
	o.Auth = auth.New(revocable{revoked: revoked}, nil)
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	return srv, sink
}

// TestSubscriptionAuth: every URI of a listen is authorized like a read of it; one it may not read refuses the stream,
// and each URI is audited with details.subscribe.
func TestSubscriptionAuth(t *testing.T) {
	srv, sink := subServer(t, &fakeFeed{}, &atomic.Bool{})
	for _, c := range []struct {
		tok  string
		uris []string
		ok   bool
	}{
		{"admin", []string{"adnek://org/state", "adnek://sites/1/state", "adnek://catalog"}, true},
		{"admin", []string{"adnek://org/state", "adnek://sites/2/state"}, false}, // another org's site
		{"admin", []string{"adnek://sites/9/state"}, false},                      // no such site
		{"admin", []string{"adnek://nope"}, false},
		{"ceiling", []string{"adnek://sites/1/state"}, false},     // the MCP policy does not cover it
		{"no-aggregate", []string{"adnek://org/state"}, false},    // a denied data class
		{"reporting-only", []string{"adnek://org/state"}, false},  // the token's toolsets
		{"reporting-only", []string{"adnek://catalog"}, true},     // the catalog is reporting
		{"ingest", []string{"adnek://catalog"}, false},            // the token's scopes
		{"admin", []string{"adnek://org/state", "a", "b"}, false}, // one bad URI refuses all
	} {
		ctx, cancel := context.WithCancel(t.Context())
		m, _ := nextMsg(t, listenStream(t, ctx, srv.URL, c.tok, c.uris...), 5*time.Second)
		acked := m != nil && m["method"] == "notifications/subscriptions/acknowledged"
		if acked != c.ok {
			t.Errorf("%s %v: first message %v, want acknowledged %v", c.tok, c.uris, m, c.ok)
		}
		cancel()
	}
	var subs int
	for _, e := range sink.calls() {
		if e.Details["subscribe"] == true {
			subs++
		}
	}
	if subs == 0 {
		t.Error("no mcp.tool_called entries with details.subscribe")
	}
}

// TestSubscriptionNotify: a change from the feed reaches the streams of its org and site (once, after notifyDelay),
// not those of another org or site; the catalog only for catalog changes.
func TestSubscriptionNotify(t *testing.T) {
	old := notifyDelay
	notifyDelay = 50 * time.Millisecond
	t.Cleanup(func() { notifyDelay = old })
	feed := &fakeFeed{}
	srv, _ := subServer(t, feed, &atomic.Bool{})
	ch := listenStream(t, t.Context(), srv.URL, "admin", "adnek://sites/1/state", "adnek://catalog")
	if m, _ := nextMsg(t, ch, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("no acknowledgment: %v", m)
	}
	updated := func() []string {
		var uris []string
		for {
			m, ok := nextMsg(t, ch, 500*time.Millisecond)
			if m == nil || !ok {
				return uris
			}
			if m["method"] == "notifications/resources/updated" {
				p := m["params"].(map[string]any)
				if p["_meta"].(map[string]any)["io.modelcontextprotocol/subscriptionId"] == nil {
					t.Errorf("notification without subscription id: %v", m)
				}
				uris = append(uris, p["uri"].(string))
			}
		}
	}
	feed.publish(2, 2, "goal.created") // another org
	feed.publish(1, 3, "site.updated") // another site of the org
	if got := updated(); len(got) != 0 {
		t.Errorf("notified of other changes: %v", got)
	}
	feed.publish(1, 1, "site.privacy_changed")
	feed.publish(1, 1, "site.updated") // coalesced with the one before
	if got := updated(); fmt.Sprint(got) != "[adnek://sites/1/state]" {
		t.Errorf("site change: %v", got)
	}
	feed.publish(1, 1, "goal.created")
	if got := updated(); len(got) != 2 {
		t.Errorf("goal change: %v, want the site state and the catalog", got)
	}
}

// TestSubscriptionRevoked: the periodic check ends the stream once the token is revoked (the listen's result, then
// the end of the stream).
func TestSubscriptionRevoked(t *testing.T) {
	old := listenCheck
	listenCheck = 100 * time.Millisecond
	t.Cleanup(func() { listenCheck = old })
	revoked := &atomic.Bool{}
	srv, _ := subServer(t, &fakeFeed{}, revoked)
	ch := listenStream(t, t.Context(), srv.URL, "revocable", "adnek://org/state")
	if m, _ := nextMsg(t, ch, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("no acknowledgment: %v", m)
	}
	if m, ok := nextMsg(t, ch, 500*time.Millisecond); m != nil || !ok {
		t.Fatalf("stream ended before revocation: %v", m)
	}
	revoked.Store(true)
	var result bool
	for {
		m, ok := nextMsg(t, ch, 5*time.Second)
		if !ok {
			break
		}
		if m == nil {
			t.Fatal("stream still open after revocation")
		}
		result = result || m["result"] != nil
	}
	if !result {
		t.Error("no listen result before the stream ended")
	}
}

// TestSubscriptionLimits: at most maxSubscriptions URIs per credential across its streams, refused before any URI is
// authorized or audited (MCPA-2); duplicates count once; a listen counts against the call limits.
func TestSubscriptionLimits(t *testing.T) {
	old := maxSubscriptions
	maxSubscriptions = 3
	t.Cleanup(func() { maxSubscriptions = old })
	srv, sink := subServer(t, &fakeFeed{}, &atomic.Bool{})
	var many []string
	for i := range 1000 {
		many = append(many, fmt.Sprintf("adnek://sites/%d/state", i+100))
	}
	if m, _ := nextMsg(t, listenStream(t, t.Context(), srv.URL, "admin", many...), 5*time.Second); m == nil || m["error"] == nil {
		t.Errorf("%d URIs: %v, want an error", len(many), m)
	}
	if got := sink.take(); len(got) != 0 {
		t.Errorf("%d URIs over the limit wrote %d audit entries, want none", len(many), len(got))
	}
	dup := slices.Repeat([]string{"adnek://org/state"}, 50)
	if m, _ := nextMsg(t, listenStream(t, t.Context(), srv.URL, "admin", dup...), 5*time.Second); m == nil ||
		m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("one URI 50 times: %v", m)
	}
	ch := listenStream(t, t.Context(), srv.URL, "admin", "adnek://sites/1/state", "adnek://catalog") // 1 + 2: the limit
	if m, _ := nextMsg(t, ch, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("up to the limit: %v", m)
	}
	if m, _ := nextMsg(t, listenStream(t, t.Context(), srv.URL, "admin", "adnek://catalog"), 5*time.Second); m == nil || m["error"] == nil {
		t.Errorf("one more: %v, want an error", m)
	}
	if m, _ := nextMsg(t, listenStream(t, t.Context(), srv.URL, "listen-once", "adnek://catalog"), 5*time.Second); m == nil ||
		m["method"] != "notifications/subscriptions/acknowledged" {
		t.Errorf("another credential: %v", m)
	}
	if m, _ := nextMsg(t, listenStream(t, t.Context(), srv.URL, "listen-once", "adnek://org/state"), 5*time.Second); m == nil ||
		!strings.Contains(fmt.Sprint(m["error"]), "calls per minute") {
		t.Errorf("a second listen within its per_min limit of 1: %v", m)
	}
}

// TestChangesState: what the app publishes.
func TestChangesState(t *testing.T) {
	for action, want := range map[string]bool{"site.updated": true, "goal.created": true, "member.role_changed": true,
		"policy.changed": true, "alert.tested": false, "mcp.tool_called": false, "auth.login": false, "visits.read": false} {
		if ChangesState(action) != want {
			t.Errorf("%s: %v", action, !want)
		}
	}
}

// TestSubscriptionHealth: a site's tracking health changing (here: the collector starts dropping its events) notifies
// its state and the org's at the next check, without any audited change.
func TestSubscriptionHealth(t *testing.T) {
	oldCheck, oldDelay := listenCheck, notifyDelay
	listenCheck, notifyDelay = 100*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { listenCheck, notifyDelay = oldCheck, oldDelay })
	var dropping atomic.Bool
	o := resourceOptions(&auditSink{})
	o.Drops = func(uint32) (map[string]int64, error) {
		if dropping.Load() {
			return map[string]int64{"host": 3}, nil
		}
		return map[string]int64{}, nil
	}
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	ch := listenStream(t, t.Context(), srv.URL, "admin", "adnek://org/state", "adnek://sites/1/state")
	if m, _ := nextMsg(t, ch, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("no acknowledgment: %v", m)
	}
	if m, _ := nextMsg(t, ch, 300*time.Millisecond); m != nil {
		t.Fatalf("notified without a change: %v", m)
	}
	dropping.Store(true)
	got := map[string]bool{}
	for len(got) < 2 {
		m, _ := nextMsg(t, ch, 2*time.Second)
		if m == nil {
			t.Fatalf("health change notified %v, want both resources", got)
		}
		got[m["params"].(map[string]any)["uri"].(string)] = true
	}
}
