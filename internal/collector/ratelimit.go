package collector

import (
	"context"
	"net/netip"
	"strconv"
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

// allowRequest applies the rate limits to a request's events at now. A request with an ingest token counts against
// that token's bucket only (ADNEK_INGEST_RATE). Other events count per client address; with a publishable key per
// (address, key), and every key's events together against a per-key ceiling of appIPFactor times the per-client limit.
// Events of app sites (kind app) with a vid count per install, in the bucket of (address[, key], vid) with the normal
// per-client limit, and together against a per-address ceiling of appIPFactor times that limit, so one NAT address
// with many devices is not throttled while one client rotating vids still is.
// The most specific bucket is taken first and the shared per-key ceiling last, so a request refused by its own install
// or address bucket takes nothing from buckets other clients share (with Valkey even a refused take counts).
// ponytail: a request refused by a later bucket has already taken tokens from its own earlier ones; that only slows
// the client that hit the ceiling.
func (c *Collector) allowRequest(ctx context.Context, ip netip.Addr, ps []payload, now time.Time) bool {
	if len(ps) > 0 && ps[0].token != nil { // the token is the request's, so every event has it
		return c.toks.take("t"+strconv.FormatInt(ps[0].token.ID, 10), len(ps), now)
	}
	web, appIP, install := map[string]int{}, map[string]int{}, map[string]int{}
	perKey := map[int64]int{}
	for _, p := range ps {
		base := clientKey(ip)
		if p.key != nil {
			base += "|k" + strconv.FormatInt(p.key.ID, 10)
			perKey[p.key.ID]++
		}
		if site, _ := c.o.Sites.Lookup(ctx, p.Site); site.Kind == sites.KindApp && vidRe.MatchString(p.VID) {
			appIP[base]++
			install[base+"|"+p.VID]++
		} else {
			web[base]++
		}
	}
	for k, n := range install {
		if !c.rate.take(k, n, now) {
			return false
		}
	}
	for k, n := range web {
		if !c.rate.take(k, n, now) {
			return false
		}
	}
	for k, n := range appIP {
		if !c.appIP.take(k, n, now) {
			return false
		}
	}
	for id, n := range perKey {
		if !c.keys.take("k"+strconv.FormatInt(id, 10), n, now) {
			return false
		}
	}
	return true
}

// excIPShare is the share of a site's exception bucket (ADNEK_EXCEPTION_RATE, _BURST) one client address may use, so
// forged exceptions from one source cannot silence the site's real errors.
// ponytail: IPv6 /64s are cheap, so many sources still can; key by fingerprint as well if that is seen.
const excIPShare = 5

// recBytesRate and recBytesBurst bound the recording bytes per client address (bytes per second, burst), so one
// source cannot use up a site's daily recording budget (ADNEK_RECORDINGS_SITE_DAY_MB) in minutes. A visitor
// uploads a few KB per 5 s after a first snapshot of up to a few hundred KB.
// ponytail: fixed; make them ADNEK_* settings if large single-NAT audiences hit them.
const (
	recBytesRate  = 64 << 10
	recBytesBurst = 2 << 20
)
