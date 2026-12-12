package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/querylimit"
)

// A query rejected by the per-org concurrency limit is a 429 with Retry-After (M3).
func TestRunQueryBusy(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{err: fmt.Errorf("run: %w", querylimit.ErrBusy)})
	resp := api.Post("/api/v1/query", bearer("org1"),
		map[string]any{"site_ids": []uint32{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}})
	if resp.Code != http.StatusTooManyRequests || resp.Header().Get("Retry-After") != querylimit.RetryAfter {
		t.Fatalf("status %d, Retry-After %q: %s", resp.Code, resp.Header().Get("Retry-After"), resp.Body)
	}
}

// One principal gets at most maxLiveStreams open /live streams; a closed one frees its slot (L4).
func TestLiveStreamCap(t *testing.T) {
	srv, ended := liveServer(t, Options{Realtime: &fakeRealtime{}})
	ctx, cancel := context.WithCancel(t.Context())
	for range maxLiveStreams {
		_, r := openLive(t, ctx, srv.URL)
		frame(t, r)
	}
	get := func() int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/sites/1/live", nil)
		req.Header.Set("Authorization", "Bearer org1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(); code != http.StatusTooManyRequests {
		t.Fatalf("stream %d: status %d, want 429", maxLiveStreams+1, code)
	}
	<-ended // the rejected request
	cancel()
	for range maxLiveStreams {
		<-ended
	}
	_, r := openLive(t, t.Context(), srv.URL)
	frame(t, r)
}

// allowed_hosts is read and patched like the other privacy lists, normalised (M2a).
func TestPrivacyAllowedHosts(t *testing.T) {
	o := Options{Privacy: fakePrivacy{}}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))
	resp := api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"allowed_hosts": []string{"https://Staging.Example.com/", "localhost"}})
	var got Privacy
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got) != nil ||
		!slices.Equal(got.AllowedHosts, []string{"staging.example.com", "localhost"}) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"allowed_hosts": []string{"not a host!"}}); resp.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid host: %d", resp.Code)
	}
}
