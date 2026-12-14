//go:build integration

package iam

import (
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Two limiter instances (as in two api replicas) share one count in Valkey; with Valkey gone each falls back to
// its own in-memory window.
func TestLimiterValkeyShared(t *testing.T) {
	ctx := t.Context()
	ctr, err := testcontainers.Run(ctx, "valkey/valkey:8-alpine",
		testcontainers.WithExposedPorts("6379/tcp"), testcontainers.WithWaitStrategy(wait.ForListeningPort("6379/tcp")))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := ctr.PortEndpoint(ctx, "6379/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	stop, err := ShareLimits("redis://"+addr, []byte("pepper"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	s := sharedLimits.Load()

	a, b := NewLimiter("login_account", 5, 15*time.Minute), NewLimiter("login_account", 5, 15*time.Minute)
	now := time.Now()
	for i := range 5 {
		l := a
		if i%2 == 1 {
			l = b
		}
		if _, blocked := b.Blocked("acct:x@example.com", now); blocked {
			t.Fatalf("blocked after %d failures", i)
		}
		if n := l.Add("acct:x@example.com", now); n != i+1 {
			t.Fatalf("Add = %d, want shared count %d", n, i+1)
		}
	}
	for _, l := range []*Limiter{a, b} { // each saw only 2 or 3 failures itself
		if ra, blocked := l.Blocked("acct:x@example.com", now); !blocked || ra <= 0 || ra > 15*time.Minute {
			t.Errorf("Blocked = %v, %v; want blocked by the shared count", ra, blocked)
		}
	}
	if _, blocked := a.Blocked("acct:y@example.com", now); blocked {
		t.Error("keys are not independent")
	}
	if _, blocked := NewLimiter("login_ip", 5, time.Hour).Blocked("acct:x@example.com", now); blocked {
		t.Error("limiters with different names share a count")
	}
	// The key is hashed: Valkey holds no email address.
	key := a.sharedKey(s, "acct:x@example.com")
	if n, err := s.c.Do(ctx, s.c.B().Get().Key(key).Build()).AsInt64(); err != nil || n != 5 {
		t.Errorf("counter %s = %d, %v", key, n, err)
	}
	if ttl, err := s.c.Do(ctx, s.c.B().Pttl().Key(key).Build()).AsInt64(); err != nil || ttl <= 0 {
		t.Errorf("counter PTTL = %d, %v; want an expiry", ttl, err)
	}

	b.Reset("acct:x@example.com") // a successful login on one replica clears the account everywhere
	if _, blocked := a.Blocked("acct:x@example.com", now); blocked {
		t.Error("Reset on one instance did not clear the shared count")
	}

	t.Run("collector take", func(t *testing.T) {
		c1, c2 := NewLimiter("collector", 10, time.Minute), NewLimiter("collector", 10, time.Minute)
		if ok, decided := c1.TakeShared("192.0.2.1", 6); !ok || !decided {
			t.Fatalf("first take = %v, %v", ok, decided)
		}
		if ok, decided := c2.TakeShared("192.0.2.1", 5); ok || !decided {
			t.Errorf("take over the shared limit = %v, %v; want refused", ok, decided)
		}
	})

	t.Run("take is atomic across replicas", func(t *testing.T) {
		r1, r2 := NewLimiter("mcp_per_min", 0, time.Minute), NewLimiter("mcp_per_min", 0, time.Minute)
		if _, ok := r1.Take("token:1", 1, now); !ok {
			t.Fatal("first take refused")
		}
		if ra, ok := r2.Take("token:1", 1, now); ok || ra <= 0 {
			t.Errorf("take over the shared limit on the other replica = %v, %v; want refused", ok, ra)
		}
		if n := r1.Count("token:1", now); n != 1 {
			t.Errorf("shared count after a refused take = %d, want 1 (the refusal is undone)", n)
		}
		r1.Give("token:1", now)
		if _, ok := r2.Take("token:1", 1, now); !ok {
			t.Error("take after Give refused")
		}
	})

	t.Run("valkey down falls back to memory", func(t *testing.T) {
		if err := ctr.Stop(ctx, nil); err != nil {
			t.Fatal(err)
		}
		l := NewLimiter("fallback", 2, time.Hour)
		start := time.Now()
		l.Add("k", now)
		l.Add("k", now)
		if _, blocked := l.Blocked("k", now); !blocked {
			t.Error("in-memory limit not applied while Valkey is down")
		}
		if _, blocked := l.Blocked("other", now); blocked {
			t.Error("Valkey outage blocked an unused key (must fail open)")
		}
		if _, decided := l.TakeShared("k", 1); decided {
			t.Error("TakeShared decided while Valkey is down")
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("limit checks took %v with Valkey down; want the back-off to skip it", d)
		}
	})
}
