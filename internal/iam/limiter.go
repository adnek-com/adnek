package iam

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Limiter counts events per key in a window (brute-force and abuse limits, §5.6). Every process keeps a sliding
// window in memory (time is passed in, so tests need no clock). Once ShareLimits has run (ADNEK_VALKEY_URL set),
// the count that decides is a fixed-window counter in Valkey shared by every replica, so N api pods allow the limit
// once, not N times. The in-memory window keeps counting as well: it is the fallback while Valkey is unreachable.
type Limiter struct {
	name   string // namespace of the Valkey keys
	limit  int
	window time.Duration
	mu     sync.Mutex
	hits   map[string][]time.Time
	swept  time.Time // last full sweep
}

// NewLimiter allows limit events per window per key. name must be unique per limiter: it separates the shared
// counters of different limiters in Valkey.
func NewLimiter(name string, limit int, window time.Duration) *Limiter {
	return &Limiter{name: name, limit: limit, window: window, hits: map[string][]time.Time{}}
}

// Blocked reports whether key reached the limit at now, and for how long it stays blocked.
func (l *Limiter) Blocked(key string, now time.Time) (retryAfter time.Duration, blocked bool) {
	if ra, b := l.memBlocked(key, now); b {
		return ra, true
	}
	if s := sharedLimits.Load(); s != nil {
		if n, ttl, err := s.peek(l.sharedKey(s, key)); err == nil && n >= int64(l.limit) {
			return l.ttl(ttl), true
		}
	}
	return 0, false
}

// Add records one event (a failure) for key and returns the count in the current window (the shared one if
// Valkey answered).
func (l *Limiter) Add(key string, now time.Time) int {
	n := l.memAdd(key, now)
	if s := sharedLimits.Load(); s != nil {
		if c, _, err := s.incr(l.sharedKey(s, key), 1, l.window); err == nil {
			return max(n, int(c))
		}
	}
	return n
}

// Count is key's count in the current window at now (the shared one if Valkey answered and counted more); it
// records nothing.
func (l *Limiter) Count(key string, now time.Time) int {
	l.mu.Lock()
	n := len(l.prune(key, now))
	l.mu.Unlock()
	if s := sharedLimits.Load(); s != nil {
		if c, _, err := s.peek(l.sharedKey(s, key)); err == nil && c > int64(n) {
			n = int(c)
		}
	}
	return n
}

// Reset forgets key (after a successful login).
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.hits, key)
	l.mu.Unlock()
	if s := sharedLimits.Load(); s != nil {
		s.del(l.sharedKey(s, key))
	}
}

// Take counts one event for key if fewer than limit are counted in the window at now, else refuses it with the time
// until one expires. Increment and compare are one step (in memory under the lock, in Valkey INCRBY and an undo
// when over), so concurrent callers never pass the limit together; a limit lower than the current count refuses
// until the window has dropped below it. The limiter's own limit is not used.
func (l *Limiter) Take(key string, limit int, now time.Time) (retryAfter time.Duration, ok bool) {
	l.mu.Lock()
	h := l.prune(key, now)
	if len(h) >= limit {
		l.mu.Unlock()
		if limit <= 0 {
			return l.window, false
		}
		return h[len(h)-limit].Add(l.window).Sub(now), false
	}
	l.hits[key] = append(h, now)
	l.mu.Unlock()
	if s := sharedLimits.Load(); s != nil {
		k := l.sharedKey(s, key)
		if c, ttl, err := s.incr(k, 1, l.window); err == nil && c > int64(limit) {
			_, _, _ = s.incr(k, -1, l.window)
			l.forget(key, now)
			return l.ttl(ttl), false
		}
	}
	return 0, true
}

// Try is Take with the limiter's own limit: brute-force limits count an attempt before checking it, so concurrent
// attempts never pass the limit together. Give the event back when the attempt succeeds.
func (l *Limiter) Try(key string, now time.Time) (retryAfter time.Duration, ok bool) {
	return l.Take(key, l.limit, now)
}

// Give takes back one event Take counted for key at now (a later check of the same call refused it).
func (l *Limiter) Give(key string, now time.Time) {
	l.forget(key, now)
	if s := sharedLimits.Load(); s != nil {
		_, _, _ = s.incr(l.sharedKey(s, key), -1, l.window)
	}
}

// forget removes the in-memory event of key at now (the latest such one).
func (l *Limiter) forget(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hits[key]
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Equal(now) {
			l.hits[key] = slices.Delete(h, i, i+1)
			return
		}
	}
}

// TakeShared adds n events for key to the shared counter and reports whether they fit in the limit. decided is
// false without Valkey or while it is unreachable: the caller then applies its own in-process limit (the
// collector's token bucket). The in-memory window is not touched.
func (l *Limiter) TakeShared(key string, n int) (allowed, decided bool) {
	s := sharedLimits.Load()
	if s == nil {
		return false, false
	}
	c, _, err := s.incr(l.sharedKey(s, key), n, l.window)
	if err != nil {
		return false, false
	}
	return c <= int64(l.limit), true
}

func (l *Limiter) ttl(ttl time.Duration) time.Duration {
	if ttl <= 0 || ttl > l.window {
		return l.window
	}
	return ttl
}

// Budget sums amounts per key (bytes a credential's queries read) over a fixed window that starts with the key's first
// amount. Like Limiter it counts in memory and, once ShareLimits has run, in Valkey for every replica together (the
// larger sum decides; the in-memory one is the fallback while Valkey is unreachable).
type Budget struct {
	name   string // namespace of the Valkey keys, unique per budget
	window time.Duration
	mu     sync.Mutex
	sums   map[string]budgetSum
}

type budgetSum struct {
	start time.Time
	n     int64
}

// NewBudget returns a Budget summing per window.
func NewBudget(name string, window time.Duration) *Budget {
	return &Budget{name: name, window: window, sums: map[string]budgetSum{}}
}

// Add adds n to key's sum at now and returns the sum of the current window.
func (b *Budget) Add(key string, n int64, now time.Time) int64 {
	b.mu.Lock()
	s := b.current(key, now)
	if s.n == 0 {
		s.start = now
	}
	s.n += n
	b.sums[key] = s
	b.mu.Unlock()
	if sh := sharedLimits.Load(); sh != nil {
		if c, _, err := sh.incr(sh.key(b.name, key), int(n), b.window); err == nil {
			return max(s.n, c)
		}
	}
	return s.n
}

// Used returns key's sum in the current window at now and the time until that window ends (0 without a sum).
func (b *Budget) Used(key string, now time.Time) (int64, time.Duration) {
	b.mu.Lock()
	s := b.current(key, now)
	b.mu.Unlock()
	left := time.Duration(0)
	if s.n > 0 {
		left = s.start.Add(b.window).Sub(now)
	}
	if sh := sharedLimits.Load(); sh != nil {
		if c, ttl, err := sh.peek(sh.key(b.name, key)); err == nil && c > s.n {
			return c, min(max(ttl, 0), b.window)
		}
	}
	return s.n, left
}

// current returns key's sum at now, a zero one once its window has ended (b.mu held).
func (b *Budget) current(key string, now time.Time) budgetSum {
	s := b.sums[key]
	if s.n > 0 && now.Sub(s.start) >= b.window {
		delete(b.sums, key)
		return budgetSum{}
	}
	return s
}

func (l *Limiter) memBlocked(key string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.prune(key, now)
	if len(h) < l.limit {
		return 0, false
	}
	return h[len(h)-l.limit].Add(l.window).Sub(now), true
}

func (l *Limiter) memAdd(key string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := append(l.prune(key, now), now)
	l.hits[key] = h
	// Large maps (IP sprays) are swept at most 4 times per window, so the O(n) sweep under the lock is amortised
	// and stale keys live at most 1.25 windows.
	if len(l.hits) > 100_000 && now.Sub(l.swept) >= l.window/4 {
		l.swept = now
		for k := range l.hits {
			l.prune(k, now)
		}
	}
	return len(h)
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

// sharedKey is the Valkey key of key: an HMAC of it, so Valkey holds no email addresses or client addresses.
// ponytail: without ADNEK_PSEUDONYM_KEY / ADNEK_SECRET_KEY the hash is unkeyed and an IPv4 address can be found by
// enumeration while its counter lives (at most one window).
func (l *Limiter) sharedKey(s *sharedStore, key string) string { return s.key(l.name, key) }

func (s *sharedStore) key(name, key string) string {
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(key))
	return "adnek:rl:" + name + ":" + hex.EncodeToString(m.Sum(nil)[:16])
}

// sharedLimits is set once at startup by ShareLimits. Package-level because limiters are created deep inside
// services and handlers (iam, api, auth, oauth, collector) and one Valkey serves all of them.
var sharedLimits atomic.Pointer[sharedStore]

// sharedTimeout bounds one Valkey round trip of a limit check, sharedBackoff how long the limiters count per
// process after a failed one before they try Valkey again.
const (
	sharedTimeout = 250 * time.Millisecond
	sharedBackoff = 10 * time.Second
)

type sharedStore struct {
	c      valkey.Client
	secret []byte
	down   atomic.Int64 // Unix ns until which Valkey is skipped after an error
}

// ShareLimits makes every Limiter count in the Valkey at url (valkey:// or redis://). secret keys the hashed
// counter names (nil: unkeyed SHA-256). The returned stop closes the client and returns the limiters to
// per-process counting.
//
// Failure behaviour: fail open to the per-process counts. While Valkey is unreachable each limiter decides on its
// own in-memory window (the pre-Valkey behaviour: N replicas allow N times the limit) and a warning is logged at
// most every sharedBackoff. Chosen for availability: a Valkey outage must not lock everyone out of signing in, and
// the per-process limits still bound brute force. valkey-go dials in NewClient, so a Valkey that is unreachable at
// start fails the start (like the worker's session store), which surfaces a wrong URL at once.
func ShareLimits(url string, secret []byte) (stop func(), err error) {
	opt, err := valkey.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse valkey url: %w", err)
	}
	c, err := valkey.NewClient(opt)
	if err != nil {
		return nil, fmt.Errorf("connect valkey: %w", err)
	}
	sharedLimits.Store(&sharedStore{c: c, secret: secret})
	return func() { sharedLimits.Store(nil); c.Close() }, nil
}

// incrScript adds ARGV[1] to the counter and starts its window (ARGV[2] ms) if it has none: atomic, so concurrent
// replicas never leave a counter without expiry. Returns {count, pttl}.
var incrScript = valkey.NewLuaScript(`
local c = redis.call('INCRBY', KEYS[1], ARGV[1])
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
  ttl = tonumber(ARGV[2])
end
return {c, ttl}`)

var errSharedDown = errors.New("valkey limits backing off")

// do runs f with a short timeout unless Valkey failed recently; an error starts the back-off.
func (s *sharedStore) do(f func(ctx context.Context) error) error {
	if time.Now().UnixNano() < s.down.Load() {
		return errSharedDown
	}
	ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
	defer cancel()
	err := f(ctx)
	if err != nil {
		s.down.Store(time.Now().Add(sharedBackoff).UnixNano())
		slog.Warn("rate limits: valkey unreachable, counting per process", "retry_in", sharedBackoff, "err", err)
	}
	return err
}

func (s *sharedStore) incr(key string, n int, window time.Duration) (count int64, ttl time.Duration, err error) {
	err = s.do(func(ctx context.Context) error {
		r, err := incrScript.Exec(ctx, s.c, []string{key},
			[]string{strconv.Itoa(n), strconv.FormatInt(window.Milliseconds(), 10)}).AsIntSlice()
		if err == nil && len(r) != 2 {
			err = errors.New("unexpected reply")
		}
		if err == nil {
			count, ttl = r[0], time.Duration(r[1])*time.Millisecond
		}
		return err
	})
	return count, ttl, err
}

func (s *sharedStore) peek(key string) (count int64, ttl time.Duration, err error) {
	err = s.do(func(ctx context.Context) error {
		r := s.c.DoMulti(ctx, s.c.B().Get().Key(key).Build(), s.c.B().Pttl().Key(key).Build())
		n, err := r[0].AsInt64()
		if valkey.IsValkeyNil(err) {
			return nil // no counter: nothing counted in this window
		}
		if err != nil {
			return err
		}
		ms, err := r[1].AsInt64()
		if err != nil {
			return err
		}
		count, ttl = n, time.Duration(ms)*time.Millisecond
		return nil
	})
	return count, ttl, err
}

func (s *sharedStore) del(key string) {
	_ = s.do(func(ctx context.Context) error { return s.c.Do(ctx, s.c.B().Del().Key(key).Build()).Error() })
}
