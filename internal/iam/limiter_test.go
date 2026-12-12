package iam

import (
	"strconv"
	"testing"
	"time"
)

// With more than 100k keys (IPv6 sprays) Add must not sweep the whole map every time (L7), yet stale keys go.
func TestLimiterSweepAmortised(t *testing.T) {
	l := NewLimiter(100, 5*time.Minute)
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
