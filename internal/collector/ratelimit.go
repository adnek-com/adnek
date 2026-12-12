package collector

import (
	"net/netip"
	"sync"
	"time"
)

// rateLimiter is a token bucket of events per client address (IPv4 address, IPv6 /64), refilled at rate per
// second up to burst. Visitors behind one NAT share a bucket (see ADNEK_COLLECTOR_RATE in docs/configuration.md).
// ponytail: per process; each collector replica has its own buckets, so the effective limit is replicas × rate.
type rateLimiter struct {
	rate  float64
	burst float64

	mu      sync.Mutex
	buckets map[netip.Addr]*bucket
	swept   time.Time
}

type bucket struct {
	tokens float64
	at     time.Time
}

// newRateLimiter returns nil (no limit) for rate <= 0.
func newRateLimiter(rate float64, burst int) *rateLimiter {
	if rate <= 0 {
		return nil
	}
	return &rateLimiter{rate: rate, burst: float64(max(burst, 1)), buckets: map[netip.Addr]*bucket{}}
}

// allow takes n tokens from ip's bucket at now, or none if fewer are left.
func (l *rateLimiter) allow(ip netip.Addr, n int, now time.Time) bool {
	if l == nil {
		return true
	}
	if ip.Is6() && !ip.Is4In6() {
		p, _ := ip.Prefix(64)
		ip = p.Addr()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	full := time.Duration(l.burst / l.rate * float64(time.Second)) // idle time that refills a bucket
	if now.Sub(l.swept) > max(full, 10*time.Second) {              // full buckets carry no state: drop them
		for k, b := range l.buckets {
			if now.Sub(b.at) >= full {
				delete(l.buckets, k)
			}
		}
		l.swept = now
	}
	b := l.buckets[ip]
	if b == nil {
		b = &bucket{tokens: l.burst, at: now}
		l.buckets[ip] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}
