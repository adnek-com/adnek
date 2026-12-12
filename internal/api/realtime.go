package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// RealtimeSource returns a site's live snapshot; implementations share one snapshot per site between callers.
type RealtimeSource interface {
	Realtime(ctx context.Context, orgID, siteID uint32) (*semantic.Realtime, error)
}

const (
	// liveInterval is the snapshot cadence of /live. Ticks are aligned to the wall clock, so all streams
	// of a site hit the shared cache at the same moment and cause one query.
	liveInterval = 5 * time.Second
	// liveMaxAge ends a stream so the client reconnects and is re-authenticated (revoked tokens stop).
	liveMaxAge = 10 * time.Minute
	// liveWriteTimeout drops clients that stop reading.
	liveWriteTimeout = 10 * time.Second
	// maxLiveStreams caps the open /live streams of one principal (user or service account); more get 429.
	maxLiveStreams = 5
)

// liveStreams counts the open /live streams per principal.
type liveStreams struct {
	mu sync.Mutex
	m  map[string]int
}

// acquire counts a stream of p, or reports false when p already has maxLiveStreams open.
func (l *liveStreams) acquire(p authz.Principal) (release func(), ok bool) {
	key := fmt.Sprintf("%d:%d:%d:%s", p.Kind, p.UserID, p.ServiceAccountID, p.StaffPrincipal)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m[key] >= maxLiveStreams {
		return nil, false
	}
	l.m[key]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.m[key]--; l.m[key] == 0 {
			delete(l.m, key)
		}
	}, true
}

// RealtimeOutput is the response of getRealtime.
type RealtimeOutput struct {
	Body *semantic.Realtime
}

func registerRealtime(api huma.API, h *handlers) {
	o := h.o
	streams := &liveStreams{m: map[string]int{}}
	// site authorizes stats:read on one site; unknown and invisible sites are 404.
	site := func(ctx context.Context, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, authz.StatsRead, id)
		if err == nil && o.Realtime == nil {
			err = huma.Error503ServiceUnavailable("realtime is not available")
		}
		return s.OrgID, err
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "getRealtime", Method: http.MethodGet, Path: "/api/v1/sites/{id}/realtime",
		Summary:     "Realtime snapshot of a site",
		Description: "Visitors and visits in the last 5 minutes, pageviews per minute for the last 30 minutes, top pages and channels, and the latest actions (no visitor ids). Snapshots are shared per site and at most 5 seconds old.",
		Tags:        []string{"realtime"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*RealtimeOutput, error) {
		orgID, err := site(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		snap, err := o.Realtime.Realtime(ctx, orgID, in.ID)
		if errors.Is(err, querylimit.ErrBusy) {
			return nil, busy(err)
		}
		if err != nil {
			slog.ErrorContext(ctx, "realtime snapshot", "err", err)
			return nil, huma.Error500InternalServerError("realtime snapshot failed")
		}
		return &RealtimeOutput{Body: snap}, nil
	})

	snapshotSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[semantic.Realtime](), true, "")
	huma.Register(api, op(huma.Operation{
		OperationID: "streamRealtime", Method: http.MethodGet, Path: "/api/v1/sites/{id}/live",
		Summary: "Realtime stream of a site (Server-Sent Events)",
		Description: "A text/event-stream of `event: snapshot` messages, each `data:` line holding the same JSON as getRealtime: " +
			"one right away, then one every 5 seconds (aligned to the clock). Comment lines (`: keep-alive`) are sent while a " +
			"snapshot cannot be computed. The server ends the stream after 10 minutes and on shutdown; reconnect then. " +
			"Authenticate with the session cookie or the Authorization header (use fetch for tokens, since EventSource cannot set headers).",
		Tags: []string{"realtime"},
		Responses: map[string]*huma.Response{"200": {
			Description: "Server-Sent Events; every `data:` line is a realtime snapshot.",
			Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: snapshotSchema}},
		}},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*huma.StreamResponse, error) {
		orgID, err := site(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		release, ok := streams.acquire(p)
		if !ok {
			return nil, huma.ErrorWithHeaders(huma.Error429TooManyRequests(fmt.Sprintf("at most %d open live streams per account; close one first", maxLiveStreams)),
				http.Header{"Retry-After": {"10"}})
		}
		get := func(ctx context.Context) (*semantic.Realtime, error) { return o.Realtime.Realtime(ctx, orgID, in.ID) }
		return &huma.StreamResponse{Body: func(hctx huma.Context) {
			defer release()
			_, w := humago.Unwrap(hctx)
			ctx, cancel := context.WithTimeout(hctx.Context(), liveMaxAge)
			defer cancel()
			streamLive(ctx, o.Shutdown, w, get, liveInterval)
		}}, nil
	})
}

// busy is the 429 of a query rejected by the per-org concurrency limit.
func busy(err error) error {
	return huma.ErrorWithHeaders(huma.Error429TooManyRequests(err.Error()), http.Header{"Retry-After": {querylimit.RetryAfter}})
}

// streamLive writes a snapshot now and then every interval (aligned to the clock) until ctx ends,
// shutdown closes or a write fails (client gone).
func streamLive(ctx context.Context, shutdown <-chan struct{}, w http.ResponseWriter,
	get func(context.Context) (*semantic.Realtime, error), interval time.Duration) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }() // the connection may serve another request

	send := func(frame []byte) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(liveWriteTimeout)) // unsupported in tests: ignore
		if _, err := w.Write(frame); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	var last *semantic.Realtime
	tick := func() bool {
		snap, err := get(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			slog.WarnContext(ctx, "realtime snapshot", "err", err)
			return send([]byte(": keep-alive\n\n"))
		}
		if snap == last { // the shared cache still holds the snapshot this stream sent
			return true
		}
		last = snap
		b, err := json.Marshal(snap)
		if err != nil {
			slog.ErrorContext(ctx, "encode realtime snapshot", "err", err)
			return false
		}
		return send(append(append([]byte("event: snapshot\ndata: "), b...), '\n', '\n'))
	}

	if !tick() {
		return
	}
	next := func() time.Duration { now := time.Now(); return now.Truncate(interval).Add(interval).Sub(now) }
	t := time.NewTimer(next())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-shutdown:
			return
		case <-t.C:
			if !tick() {
				return
			}
			t.Reset(next())
		}
	}
}
