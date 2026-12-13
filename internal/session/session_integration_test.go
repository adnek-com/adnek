//go:build integration

package session

import (
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestValkeyIntegration(t *testing.T) {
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
	v, err := NewValkey("redis://"+addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	if err := v.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	t.Run("attribution", func(t *testing.T) {
		v30, err := NewValkey("redis://"+addr, 30*time.Minute) // testAttribution's timeout
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(v30.Close)
		testAttribution(t, v30, 1)
		ttl, err := v30.c.Do(ctx, v30.c.B().Ttl().Key(valkeyKey(1, 1)).Build()).AsInt64()
		if want := int64((30*time.Minute + valkeyTTLSlack).Seconds()); err != nil || ttl <= 0 || ttl > want {
			t.Errorf("TTL = %d, %v; want garbage-collection TTL in (0, %d]", ttl, err, want)
		}
	})

	t.Run("legacy value without event time keeps its session", func(t *testing.T) {
		key := valkeyKey(1, 5)
		if err := v.c.Do(ctx, v.c.B().Set().Key(key).Value(`{"id":77,"attribution":{"ch":"search"}}`).Ex(time.Minute).Build()).Error(); err != nil {
			t.Fatal(err)
		}
		s, err := v.Session(ctx, 1, 5, time.Now(), Attribution{Channel: "website"})
		if err != nil || s.ID != 77 || s.Channel != "search" {
			t.Fatalf("got %+v, %v; want stored session 77", s, err)
		}
	})

	t.Run("adopt", func(t *testing.T) {
		v30, err := NewValkey("redis://"+addr, 30*time.Minute) // testAdopt's timeout (site 9: no other subtest uses it)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(v30.Close)
		testAdopt(t, v30)
	})

	t.Run("live", func(t *testing.T) {
		v30, err := NewValkey("redis://"+addr, 30*time.Minute) // testLive's timeout
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(v30.Close)
		testLive(t, v30)
	})

	t.Run("event-time timeout", func(t *testing.T) {
		first := Attribution{Channel: "direct", EntryPath: "/"}
		a, err := v.Session(ctx, 1, 2, time.Now(), first)
		if err != nil {
			t.Fatal(err)
		}
		for range 3 { // 3×600ms > 1s timeout: only alive because each event slides it
			time.Sleep(600 * time.Millisecond)
			b, err := v.Session(ctx, 1, 2, time.Now(), Attribution{Channel: "website"})
			if err != nil || b != a {
				t.Fatalf("within sliding timeout: got %+v, %v; want %+v", b, err, a)
			}
		}
		time.Sleep(1500 * time.Millisecond)
		c, err := v.Session(ctx, 1, 2, time.Now(), Attribution{Channel: "search"})
		if err != nil || c.ID == a.ID || c.Channel != "search" {
			t.Fatalf("after timeout: got %+v, %v; want new session with channel search", c, err)
		}
	})

	t.Run("legacy plain id is replaced", func(t *testing.T) {
		key := valkeyKey(1, 3)
		if err := v.c.Do(ctx, v.c.B().Set().Key(key).Value("12345").Ex(time.Minute).Build()).Error(); err != nil {
			t.Fatal(err)
		}
		first := Attribution{Channel: "direct", EntryPath: "/x"}
		s, err := v.Session(ctx, 1, 3, time.Now(), first)
		if err != nil || s.ID == 12345 || s.Attribution != first {
			t.Fatalf("got %+v, %v; want new session with %+v", s, err, first)
		}
		again, err := v.Session(ctx, 1, 3, time.Now(), Attribution{})
		if err != nil || again != s {
			t.Fatalf("got %+v, %v; want stored %+v", again, err, s)
		}
	})

	t.Run("concurrent first events share one session", func(t *testing.T) {
		got := make([]Session, 16)
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() { got[i], _ = v.Session(ctx, 1, 4, time.Now(), Attribution{EntryPath: "/c"}) })
		}
		wg.Wait()
		for _, s := range got {
			if s.ID == 0 || s != got[0] {
				t.Fatalf("concurrent calls returned different sessions: %+v", got)
			}
		}
	})
}
