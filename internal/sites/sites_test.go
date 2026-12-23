package sites

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestValidCurrency(t *testing.T) {
	for _, tc := range []struct {
		code string
		want bool
	}{
		{"EUR", true}, {"USD", true}, {"AED", true}, {"ZWL", true},
		{"", false}, {"eur", false}, {"EU", false}, {"EURO", false}, {"XYZ", false},
		{"EUR USD", false}, {"R U", false}, {" EU", false},
	} {
		if got := ValidCurrency(tc.code); got != tc.want {
			t.Errorf("ValidCurrency(%q) = %v, want %v", tc.code, got, tc.want)
		}
	}
}

func TestActivityCache(t *testing.T) {
	calls := map[uint32]int{}
	fail := false
	c := NewActivityCache(func(_ context.Context, orgID uint32) (map[uint32]Activity, error) {
		calls[orgID]++
		if fail {
			return nil, errors.New("down")
		}
		return map[uint32]Activity{orgID: {}}, nil
	}, time.Hour)

	for range 2 {
		if act, err := c.Activity(t.Context(), 1); err != nil || len(act) != 1 {
			t.Fatalf("Activity(1) = %v, %v", act, err)
		}
	}
	if calls[1] != 1 {
		t.Errorf("org 1 loaded %d times, want 1 (cached)", calls[1])
	}
	fail = true
	if _, err := c.Activity(t.Context(), 2); err == nil {
		t.Error("error not returned")
	}
	if _, err := c.Activity(t.Context(), 1); err != nil {
		t.Errorf("cached org 1 failed: %v", err)
	}
	fail = false
	if _, err := c.Activity(t.Context(), 2); err != nil || calls[2] != 2 {
		t.Errorf("errors must not be cached: calls=%d err=%v", calls[2], err)
	}

	c.ttl = 0 // expired
	if _, err := c.Activity(t.Context(), 1); err != nil || calls[1] != 2 {
		t.Errorf("expired entry not reloaded: calls=%d err=%v", calls[1], err)
	}
}

func TestRegistryLookupRefreshesOnMiss(t *testing.T) {
	var mu sync.Mutex
	list, loads := []Site{{ID: 1}}, 0
	r := NewRegistry(func(context.Context) ([]Site, error) {
		mu.Lock()
		defer mu.Unlock()
		loads++
		return slices.Clone(list), nil
	}, time.Hour, slog.New(slog.DiscardHandler))
	if err := r.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	list = append(list, Site{ID: 2}) // created after the last refresh
	mu.Unlock()
	if _, ok := r.Lookup(t.Context(), 2); !ok {
		t.Fatal("new site not found after on-demand refresh")
	}
	if loads != 2 {
		t.Fatalf("loads = %d, want 2", loads)
	}

	// A flood of unknown ids, concurrent and sequential, reloads at most once per MissRefreshInterval.
	r.lastMiss = time.Time{}
	var wg sync.WaitGroup
	for i := range 500 {
		wg.Go(func() { r.Lookup(t.Context(), uint32(1000+i)) })
	}
	wg.Wait()
	if loads != 3 {
		t.Errorf("loads after flood = %d, want 3 (one shared refresh)", loads)
	}
	if _, ok := r.Lookup(t.Context(), 1); !ok || loads != 3 {
		t.Errorf("known id must not reload: loads = %d", loads)
	}

	// ING-9: ids far above the highest known one (random ids from unauthenticated clients) never reload.
	r.lastMiss = time.Time{}
	if _, ok := r.Lookup(t.Context(), 4_000_000_000); ok || loads != 3 {
		t.Errorf("random id: loads = %d, want no reload", loads)
	}

	// ING-9: once a reload did not find its id (the flood above), the next free id does not reload either, until the
	// periodic refresh.
	r.lastMiss = time.Time{}
	for range 3 {
		if _, ok := r.Lookup(t.Context(), 3); ok || loads != 3 {
			t.Fatalf("next free id after a fruitless reload: loads = %d, want no reload", loads)
		}
	}
	mu.Lock()
	list = append(list, Site{ID: 3})
	mu.Unlock()
	r.interval = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, ok := r.Get(3); ok && !r.idMissed.Load() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the periodic refresh did not load site 3 and lift the pause")
		}
	}
}

func TestRegistryTrackingHosts(t *testing.T) {
	list := []Site{{ID: 1, OrgID: 7, Domain: "www.example.com", TrackingHost: "analytics.example.com", TrackingHostVerified: true}, {ID: 2, OrgID: 7, Domain: "x.de"}}
	loads := 0
	r := NewRegistry(func(context.Context) ([]Site, error) { loads++; return list, nil }, time.Hour, slog.Default())
	if err := r.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !r.IsTrackingHost("analytics.example.com") || r.IsTrackingHost("x.de") || r.IsTrackingHost("") {
		t.Error("IsTrackingHost wrong")
	}
	list = append(list, Site{ID: 3, OrgID: 8, Domain: "example.org", TrackingHost: "analytics.example.org", TrackingHostVerified: true})
	if !r.LookupTrackingHost(t.Context(), "analytics.example.org") || loads != 2 {
		t.Errorf("a new host is found by reloading (loads %d)", loads)
	}
	if r.LookupTrackingHost(t.Context(), "unknown.example") || loads != 2 {
		t.Errorf("misses reload at most once per MissRefreshInterval (loads %d)", loads)
	}
}
