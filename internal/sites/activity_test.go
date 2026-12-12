package sites

import (
	"context"
	"testing"
	"time"
)

// A site without events (setup wizard, tracking status) refreshes after EmptyActivityTTL, not after the full ttl.
func TestActivityCacheEmptySite(t *testing.T) {
	calls := 0
	c := NewActivityCache(func(context.Context, uint32) (map[uint32]Activity, error) {
		calls++
		return map[uint32]Activity{10: {}}, nil // site 10 has events, site 11 none yet
	}, time.Hour)
	age := func(d time.Duration) {
		e := c.m[1]
		e.at = time.Now().Add(-d)
		c.m[1] = e
	}
	if _, err := c.Activity(t.Context(), 1, 10, 11); err != nil || calls != 1 {
		t.Fatalf("first load: calls %d err %v", calls, err)
	}
	_, _ = c.Activity(t.Context(), 1, 11)
	if calls != 1 {
		t.Errorf("reloaded within EmptyActivityTTL (%d calls)", calls)
	}
	age(EmptyActivityTTL + time.Second)
	_, _ = c.Activity(t.Context(), 1, 10)
	if calls != 1 {
		t.Errorf("a site with events reloaded before the full ttl (%d calls)", calls)
	}
	_, _ = c.Activity(t.Context(), 1, 11)
	if calls != 2 {
		t.Errorf("a site without events not reloaded after EmptyActivityTTL (%d calls)", calls)
	}
}
