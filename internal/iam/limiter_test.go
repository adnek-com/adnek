package iam

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// With more than 100k keys (IPv6 sprays) Add must not sweep the whole map every time (L7), yet stale keys go.
func TestLimiterSweepAmortised(t *testing.T) {
	l := NewLimiter("t", 100, 5*time.Minute)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 100_001 {
		l.Add("old"+strconv.Itoa(i), t0)
	}
	start := time.Now()
	at := t0.Add(time.Second)
	for i := range 5000 {
		l.Add("new"+strconv.Itoa(i), at)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("5000 adds over a 100k-key map took %v: full sweep per Add", d)
	}
	l.Add("later", t0.Add(6*time.Minute)) // window passed: the next sweep drops every stale key
	if n := len(l.hits); n != 1 {
		t.Errorf("%d keys after the window, want 1", n)
	}
}

// Without Valkey a limiter counts in memory: Add returns the window's count and TakeShared leaves the decision to
// the caller's own limit.
func TestLimiterMemory(t *testing.T) {
	l := NewLimiter("t", 3, time.Hour)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for want := 1; want <= 3; want++ {
		if n := l.Add("k", t0); n != want {
			t.Fatalf("Add = %d, want %d", n, want)
		}
	}
	if _, b := l.Blocked("k", t0); !b {
		t.Error("not blocked at the limit")
	}
	if n, m := l.Count("k", t0), l.Count("k", t0.Add(time.Hour)); n != 3 || m != 0 {
		t.Errorf("Count = %d in the window, %d after it; want 3, 0", n, m)
	}
	if n := l.Add("k", t0.Add(time.Hour)); n != 1 {
		t.Errorf("Add after the window = %d, want 1", n)
	}
	l.Reset("k")
	if _, b := l.Blocked("k", t0.Add(time.Hour)); b {
		t.Error("blocked after Reset")
	}
	if _, decided := l.TakeShared("k", 1); decided {
		t.Error("TakeShared decided without Valkey")
	}
}

// Take counts and decides in one step: of many concurrent callers exactly limit get through (no check-then-add race),
// the limit is the caller's at each call (lowering it keeps the count), and Give returns a counted event.
func TestLimiterTake(t *testing.T) {
	l := NewLimiter("t", 0, time.Minute)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, taken := l.Take("k", 5, now); taken {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if n := ok.Load(); n != 5 || l.Count("k", now) != 5 {
		t.Fatalf("%d of 50 concurrent takes passed a limit of 5 (count %d)", n, l.Count("k", now))
	}
	if ra, taken := l.Take("k", 3, now); taken || ra <= 0 || ra > time.Minute {
		t.Errorf("a lowered limit: taken %v, retry %v; want refused with the window's wait", taken, ra)
	}
	l.Give("k", now)
	if n := l.Count("k", now); n != 4 {
		t.Errorf("Count after Give = %d, want 4", n)
	}
	if _, taken := l.Take("k", 5, now); !taken {
		t.Error("a given-back event is not free again")
	}
}

// TestBudget: a fixed window from the first amount, summed per key, reset once it ends.
func TestBudget(t *testing.T) {
	b := NewBudget("t", time.Hour)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if n, left := b.Used("k", now); n != 0 || left != 0 {
		t.Errorf("unused: %d, %v", n, left)
	}
	b.Add("k", 100, now)
	if n := b.Add("k", 50, now.Add(30*time.Minute)); n != 150 {
		t.Errorf("sum = %d, want 150", n)
	}
	if n, left := b.Used("k", now.Add(45*time.Minute)); n != 150 || left != 15*time.Minute {
		t.Errorf("used = %d, %v; want 150, 15m (the window runs from the first amount)", n, left)
	}
	if n, _ := b.Used("other", now); n != 0 {
		t.Errorf("another key = %d", n)
	}
	if n, _ := b.Used("k", now.Add(time.Hour)); n != 0 {
		t.Errorf("after the window = %d, want 0", n)
	}
	if n := b.Add("k", 7, now.Add(time.Hour)); n != 7 {
		t.Errorf("new window = %d, want 7", n)
	}
}
