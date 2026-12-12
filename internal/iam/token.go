package iam

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Token prefixes (§6.1). OAuth tokens (adko_, adkr_) are issued and verified by internal/oauth.
const (
	PrefixPersonal     = "adkp_"
	PrefixService      = "adks_"
	PrefixOAuthAccess  = "adko_"
	PrefixOAuthRefresh = "adkr_"
	PrefixLegacy       = "adk_"

	base62     = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	tokenBody  = 43 // 43 base62 characters = 256 random bits
	tokenCheck = 6  // base62 CRC-32 of prefix + body
	tokenLen   = 5 + tokenBody + tokenCheck
	legacyLen  = len(PrefixLegacy) + 43 // base64url of 32 bytes
)

// NewToken returns a token "adk{p|s|o|r}_<43 base62><6 base62 CRC-32>" (54 characters, §6.2).
func NewToken(prefix string) string {
	var b strings.Builder
	b.WriteString(prefix)
	buf := make([]byte, 64)
	for b.Len() < len(prefix)+tokenBody {
		_, _ = rand.Read(buf)
		for _, c := range buf {
			if c < 248 && b.Len() < len(prefix)+tokenBody { // 248 = 4*62: rejection sampling keeps it uniform
				b.WriteByte(base62[c%62])
			}
		}
	}
	return b.String() + checksum(b.String())
}

func checksum(s string) string {
	v := uint64(crc32.ChecksumIEEE([]byte(s)))
	out := make([]byte, tokenCheck)
	for i := tokenCheck - 1; i >= 0; i-- {
		out[i] = base62[v%62]
		v /= 62
	}
	return string(out)
}

// ParseToken returns the prefix of a well-formed token (new format with a valid checksum, or legacy adk_),
// so typos and random strings are rejected without a DB lookup.
func ParseToken(s string) (prefix string, ok bool) {
	switch {
	case len(s) == tokenLen && (strings.HasPrefix(s, PrefixPersonal) || strings.HasPrefix(s, PrefixService) ||
		strings.HasPrefix(s, PrefixOAuthAccess) || strings.HasPrefix(s, PrefixOAuthRefresh)):
		for _, c := range s[5:] {
			if !strings.ContainsRune(base62, c) {
				return "", false
			}
		}
		return s[:5], checksum(s[:5+tokenBody]) == s[5+tokenBody:]
	case len(s) == legacyLen && strings.HasPrefix(s, PrefixLegacy):
		for _, c := range s[len(PrefixLegacy):] {
			if !strings.ContainsRune(base62+"-_", c) {
				return "", false
			}
		}
		return PrefixLegacy, true
	}
	return "", false
}

// HashToken is the stored form of a static token: hex SHA-256 (as for the scaffold tokens; 256 random bits need
// no slow hash).
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// Limiter counts events per key in a sliding window (brute-force limits, §5.6). Pure apart from its own
// mutex; time is passed in, so tests need no clock.
// ponytail: in-memory per process; a cluster needs the Valkey variant (same pattern as internal/session).
type Limiter struct {
	limit  int
	window time.Duration
	mu     sync.Mutex
	hits   map[string][]time.Time
	swept  time.Time // last full sweep
}

// NewLimiter allows limit events per window per key.
func NewLimiter(limit int, window time.Duration) *Limiter {
	return &Limiter{limit: limit, window: window, hits: map[string][]time.Time{}}
}

// Blocked reports whether key reached the limit at now, and for how long it stays blocked.
func (l *Limiter) Blocked(key string, now time.Time) (retryAfter time.Duration, blocked bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.prune(key, now)
	if len(h) < l.limit {
		return 0, false
	}
	return h[len(h)-l.limit].Add(l.window).Sub(now), true
}

// Add records one event (a failure) for key.
func (l *Limiter) Add(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[key] = append(l.prune(key, now), now)
	// Large maps (IP sprays) are swept at most 4 times per window, so the O(n) sweep under the lock is amortised
	// and stale keys live at most 1.25 windows.
	if len(l.hits) > 100_000 && now.Sub(l.swept) >= l.window/4 {
		l.swept = now
		for k := range l.hits {
			l.prune(k, now)
		}
	}
}

// Reset forgets key (after a successful login).
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}

func (l *Limiter) prune(key string, now time.Time) []time.Time {
	h := l.hits[key]
	i := 0
	for i < len(h) && now.Sub(h[i]) >= l.window {
		i++
	}
	h = h[i:]
	if len(h) == 0 {
		delete(l.hits, key)
		return nil
	}
	l.hits[key] = h
	return h
}

// IPKey returns the rate-limit key of a client address: the address, IPv6 per /64 (§5.6).
func IPKey(ip netip.Addr) string {
	ip = ip.Unmap()
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

// ipPrefix returns the /24 (IPv4) or /48 (IPv6) shown in the device list; "" for an invalid address.
func ipPrefix(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	p, _ := ip.Prefix(bits)
	return p.String()
}
