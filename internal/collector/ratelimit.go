package collector

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// rateLimiter is a token bucket of events per client address (IPv4 address, IPv6 /64), refilled at rate per
// second up to burst. Visitors behind one NAT share a bucket (see ADNEK_COLLECTOR_RATE in docs/configuration.md).
// With Valkey configured (iam.ShareLimits) the replicas share one count per address instead: a fixed window of
// burst/rate seconds (at least 1 s) that holds rate × window events, so the long-run rate and the largest burst match the bucket. While
// Valkey is unreachable each process falls back to its own bucket.
// ponytail: the fixed window lets up to 2 × burst through around a window boundary; a Lua token bucket if that matters.
type rateLimiter struct {
	rate   float64
	burst  float64
	shared *iam.Limiter

	mu      sync.Mutex
	buckets map[string]*bucket // client address, or address|vid for app installs (allowRequest)
	swept   time.Time
}

type bucket struct {
	tokens float64
	at     time.Time
}

// newRateLimiter returns nil (no limit) for rate <= 0; name keys the shared (Valkey) counts.
func newRateLimiter(name string, rate float64, burst int) *rateLimiter {
	if rate <= 0 {
		return nil
	}
	b := float64(max(burst, 1))
	w := max(time.Duration(b/rate*float64(time.Second)), time.Second) // Valkey expiry has ms resolution; keep it coarse
	return &rateLimiter{rate: rate, burst: b, buckets: map[string]*bucket{},
		shared: iam.NewLimiter(name, int(rate*w.Seconds()), w)}
}

// allow takes n tokens from ip's bucket at now, or none if fewer are left.
func (l *rateLimiter) allow(ip netip.Addr, n int, now time.Time) bool {
	return l.take(clientKey(ip), n, now)
}

// clientKey is the bucket of a client address: the IPv4 address or the IPv6 /64.
func clientKey(ip netip.Addr) string {
	if ip.Is6() && !ip.Is4In6() {
		p, _ := ip.Prefix(64)
		ip = p.Addr()
	}
	return ip.String()
}

// take takes n tokens from key's bucket at now, or none if fewer are left.
func (l *rateLimiter) take(key string, n int, now time.Time) bool {
	if l == nil {
		return true
	}
	if ok, decided := l.shared.TakeShared(key, n); decided {
		return ok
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
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, at: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < float64(n) {
		return false
	}
	b.tokens -= float64(n)
	return true
}

// appIPFactor scales the per-address ceiling of app installs over the per-client limit (ADNEK_COLLECTOR_RATE and
// _BURST): many devices share one address behind carrier-grade NAT.
const appIPFactor = 20

// allowRequest applies the rate limits to a request's events at now. Events of app sites (profile app) with a vid
// count per install, in the bucket of (address, vid) with the normal per-client limit, and together against a per-address
// ceiling of appIPFactor times that limit, so one NAT address with many devices is not throttled while one client
// rotating vids still is. Every other event counts per client address as before.
// ponytail: a request refused by a later bucket has already taken tokens from the earlier ones; a 429 is rare enough.
func (c *Collector) allowRequest(ctx context.Context, ip netip.Addr, ps []payload, now time.Time) bool {
	web, apps := 0, 0
	perInstall := map[string]int{}
	for _, p := range ps {
		if site, _ := c.o.Sites.Lookup(ctx, p.Site); site.Profile == sites.ProfileApp && vidRe.MatchString(p.VID) {
			perInstall[p.VID]++
			apps++
		} else {
			web++
		}
	}
	if web > 0 && !c.rate.allow(ip, web, now) {
		return false
	}
	if apps == 0 {
		return true
	}
	key := clientKey(ip)
	if !c.appIP.take(key, apps, now) {
		return false
	}
	for vid, n := range perInstall {
		if !c.rate.take(key+"|"+vid, n, now) {
			return false
		}
	}
	return true
}
