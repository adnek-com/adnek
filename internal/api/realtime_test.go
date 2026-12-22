package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

type fakeRealtime struct {
	calls atomic.Int32
	err   error
}

func (f *fakeRealtime) Realtime(_ context.Context, orgID, siteID uint32) (*semantic.Realtime, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	return &semantic.Realtime{
		GeneratedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), VisitorsNow: uint64(orgID*100 + siteID),
		Minutes: []semantic.RealtimeMinute{}, TopPages: []semantic.RealtimeRow{{Value: "/", Visitors: 3}},
		TopChannels: []semantic.RealtimeRow{}, TopCountries: []semantic.RealtimeRow{}, Feed: []semantic.RealtimeAction{{Type: "pageview", Path: "/"}},
	}, nil
}

func TestGetRealtime(t *testing.T) {
	rt := &fakeRealtime{}
	api := newTestAPIWith(t, Options{Realtime: rt})
	resp := api.Get("/api/v1/sites/1/realtime", bearer("org1"))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || got["visitors_now"] != 101.0 || got["last_event_at"] != nil {
		t.Errorf("body = %s (%v)", resp.Body, err)
	}
	for _, leak := range []string{"visitor_id", "session_id", "ip", "user_agent"} {
		if strings.Contains(resp.Body.String(), `"`+leak+`"`) {
			t.Errorf("snapshot exposes %s", leak)
		}
	}

	for name, tc := range map[string]struct {
		api  Options
		path string
		tok  string
		want int
	}{
		"foreign site":       {Options{Realtime: rt}, "/api/v1/sites/2/realtime", "org1", http.StatusNotFound},
		"foreign site live":  {Options{Realtime: rt}, "/api/v1/sites/2/live", "org1", http.StatusNotFound},
		"missing scope":      {Options{Realtime: rt}, "/api/v1/sites/1/realtime", "ingest", http.StatusForbidden},
		"missing scope live": {Options{Realtime: rt}, "/api/v1/sites/1/live", "ingest", http.StatusForbidden},
		"unauthenticated":    {Options{Realtime: rt}, "/api/v1/sites/1/live", "nope", http.StatusUnauthorized},
		"not wired":          {Options{}, "/api/v1/sites/1/realtime", "org1", http.StatusServiceUnavailable},
		"source error":       {Options{Realtime: &fakeRealtime{err: errors.New("ch down")}}, "/api/v1/sites/1/realtime", "org1", http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := newTestAPIWith(t, tc.api).Get(tc.path, bearer(tc.tok)); resp.Code != tc.want || strings.Contains(resp.Body.String(), "ch down") {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
		})
	}
}

// liveServer serves the API on a real HTTP server; ended receives once per finished /live handler.
func liveServer(t *testing.T, o Options) (*httptest.Server, chan struct{}) {
	t.Helper()
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	mux := http.NewServeMux()
	Register(mux, o)
	ended := make(chan struct{}, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { ended <- struct{}{} }()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, ended
}

func openLive(t *testing.T, ctx context.Context, url string) (*http.Response, *bufio.Reader) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/api/v1/sites/1/live", nil)
	req.Header.Set("Authorization", "Bearer org1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d, headers = %v", resp.StatusCode, resp.Header)
	}
	return resp, bufio.NewReader(resp.Body)
}

// frame reads one SSE frame (up to the blank line).
func frame(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read frame: %v (got %q)", err, b.String())
		}
		if line == "\n" {
			return b.String()
		}
		b.WriteString(line)
	}
}

func TestLiveStream(t *testing.T) {
	rt := &fakeRealtime{}
	srv, ended := liveServer(t, Options{Realtime: rt})
	ctx, cancel := context.WithCancel(t.Context())
	_, r := openLive(t, ctx, srv.URL)

	// The first snapshot arrives right away (flushed, not buffered until the next tick).
	f := frame(t, r)
	data, ok := strings.CutPrefix(f, "event: snapshot\ndata: ")
	if !ok || strings.Count(f, "\n") != 2 {
		t.Fatalf("frame = %q", f)
	}
	var snap semantic.Realtime
	if err := json.Unmarshal([]byte(data), &snap); err != nil || snap.VisitorsNow != 101 || len(snap.Feed) != 1 {
		t.Fatalf("data = %s (%v)", data, err)
	}

	// Client disconnect ends the handler without waiting for the next tick.
	cancel()
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("handler still running after the client disconnected")
	}
	if n := rt.calls.Load(); n != 1 {
		t.Errorf("snapshots = %d, want 1", n)
	}
}

func TestLiveKeepAliveAndShutdown(t *testing.T) {
	shutdown := make(chan struct{})
	srv, ended := liveServer(t, Options{Realtime: &fakeRealtime{err: errors.New("ch down")}, Shutdown: shutdown})
	_, r := openLive(t, t.Context(), srv.URL)
	if f := frame(t, r); f != ": keep-alive\n" {
		t.Fatalf("frame = %q, want a keep-alive comment while snapshots fail", f)
	}
	close(shutdown)
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("stream not ended on shutdown")
	}
	if _, err := r.ReadString('\n'); err == nil {
		t.Error("stream still open after shutdown")
	}
}

func TestRealtimeSpec(t *testing.T) {
	b, err := OpenAPISpec("test")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			Responses   map[string]struct {
				Content map[string]any `json:"content"`
			} `json:"responses"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	if op := spec.Paths["/api/v1/sites/{id}/realtime"]["get"]; op.OperationID != "getRealtime" {
		t.Errorf("realtime op = %+v", op)
	}
	live := spec.Paths["/api/v1/sites/{id}/live"]["get"]
	if live.OperationID != "streamRealtime" || live.Responses["200"].Content["text/event-stream"] == nil {
		t.Errorf("live op = %+v", live)
	}
}

// A credential revoked while the stream is open ends it at the next tick, not after liveMaxAge.
func TestLiveStreamEndsWhenAccessIsRevoked(t *testing.T) {
	var revoked atomic.Bool
	h := &handlers{o: Options{Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		return svcToken(1, authz.StatsRead), tok == "org1" && !revoked.Load()
	}), nil)}}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/sites/1/live", nil)
	r.Header.Set("Authorization", "Bearer org1")
	s := testSites[1][0]
	if !h.stillAllowed(r, s) || h.stillAllowed(r, testSites[2][0]) {
		t.Fatal("stillAllowed: want allowed on the own site only")
	}

	rt := &fakeRealtime{}
	get := func(ctx context.Context) (*semantic.Realtime, error) { return rt.Realtime(ctx, 1, 1) }
	allowed := func(ctx context.Context) bool {
		ok := h.stillAllowed(r.WithContext(ctx), s)
		revoked.Store(true) // revoked after the first re-check
		return ok
	}
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { streamLive(t.Context(), nil, w, get, allowed, 10*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream still open after the token was revoked")
	}
	if n := strings.Count(w.Body.String(), "event: snapshot"); n != 2 {
		t.Errorf("snapshots = %d, want 2 (the first, one after the passing re-check)", n)
	}
}
