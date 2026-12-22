package semantic

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFillMinutes(t *testing.T) {
	end := time.Date(2026, 12, 10, 12, 31, 0, 0, time.UTC) // now is within 12:30
	got := fillMinutes(end, map[int64]uint64{
		end.Add(-time.Minute).Unix():      4, // current minute
		end.Add(-30 * time.Minute).Unix(): 2, // oldest minute
		end.Add(-31 * time.Minute).Unix(): 9, // outside the window
	})
	if len(got) != RealtimeMinutes {
		t.Fatalf("len = %d, want %d", len(got), RealtimeMinutes)
	}
	if !got[0].Minute.Equal(end.Add(-30*time.Minute)) || got[0].Pageviews != 2 {
		t.Errorf("first = %+v", got[0])
	}
	if last := got[RealtimeMinutes-1]; !last.Minute.Equal(time.Date(2026, 12, 10, 12, 30, 0, 0, time.UTC)) || last.Pageviews != 4 {
		t.Errorf("last = %+v", last)
	}
	var sum uint64
	for i, m := range got {
		sum += m.Pageviews
		if i > 0 && m.Minute.Sub(got[i-1].Minute) != time.Minute {
			t.Fatalf("gap at %d: %v", i, m.Minute)
		}
	}
	if sum != 6 {
		t.Errorf("sum = %d, want 6 (zero-filled, out-of-window dropped)", sum)
	}
}

func TestRealtimeCache(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	release := make(chan struct{})
	fetch := func(_ context.Context, orgID, siteID uint32, now time.Time) (*Realtime, error) {
		calls.Add(1)
		<-release
		if fail.Load() {
			return nil, errors.New("clickhouse down")
		}
		return &Realtime{GeneratedAt: now, VisitorsNow: uint64(orgID*100 + siteID)}, nil
	}
	clock := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	c := NewRealtimeCache(fetch, 4*time.Second)
	c.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }

	// 20 concurrent viewers of one site: one query.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if s, err := c.Realtime(t.Context(), 1, 7); err != nil || s.VisitorsNow != 107 {
				t.Errorf("got %+v, %v", s, err)
			}
		})
	}
	time.Sleep(20 * time.Millisecond) // let the viewers queue behind the first fetch
	close(release)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}

	// Within the ttl: cached; other site or org: own entry.
	advance(3 * time.Second)
	_, _ = c.Realtime(t.Context(), 1, 7)
	if s, _ := c.Realtime(t.Context(), 2, 7); s.VisitorsNow != 207 {
		t.Errorf("org 2 got %+v", s)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("fetches = %d, want 2", n)
	}

	// After the ttl: refreshed. Errors are cached for the ttl as well.
	advance(2 * time.Second)
	fail.Store(true)
	if _, err := c.Realtime(t.Context(), 1, 7); err == nil {
		t.Fatal("want error")
	}
	if _, err := c.Realtime(t.Context(), 1, 7); err == nil || calls.Load() != 3 {
		t.Fatalf("error not cached: calls = %d, err = %v", calls.Load(), err)
	}

	// A caller whose context is gone does not poison the entry.
	advance(5 * time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _ = c.Realtime(ctx, 1, 7)
	fail.Store(false)
	if s, err := c.Realtime(t.Context(), 1, 7); err != nil || s == nil {
		t.Fatalf("after cancelled caller: %v", err)
	}

	// Sites nobody watched for a minute are dropped.
	advance(2 * time.Minute)
	_, _ = c.Realtime(t.Context(), 1, 7)
	c.mu.Lock()
	n := len(c.sites)
	c.mu.Unlock()
	if n != 1 {
		t.Errorf("entries = %d, want 1 after sweep", n)
	}
}

// TestRealtimeCacheSharedContext: the shared snapshot is fetched without the first caller's query limits and cost, so
// an MCP connection's byte budget never fails it for the UI's viewers.
func TestRealtimeCacheSharedContext(t *testing.T) {
	var limits, cost bool
	c := NewRealtimeCache(func(ctx context.Context, _, _ uint32, _ time.Time) (*Realtime, error) {
		limits, cost = ctx.Value(limitsKey{}) != nil, CostOf(ctx) != nil
		return &Realtime{}, nil
	}, time.Second)
	ctx, _ := WithCost(WithQueryLimits(t.Context(), 1, time.Second))
	if _, err := c.Realtime(ctx, 1, 2); err != nil || limits || cost {
		t.Errorf("fetch saw limits %v, cost %v (err %v), want neither", limits, cost, err)
	}
}
