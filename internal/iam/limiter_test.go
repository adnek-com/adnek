package iam

import (
	"strconv"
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
