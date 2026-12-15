package sites

// Ingest credentials (docs/tracking/server-side.md): publishable keys (adkw_…, one site each, public) and service
// tokens with ingest:write (adks_…, secret). The collector checks both against the registry in memory, without a
// database lookup per request; the registry reloads them with the sites (ADNEK_SITE_REFRESH_INTERVAL), so a revoked
// key or token stops working within that interval. An unknown hash reloads only the credentials, rate-limited and
// remembered as unknown for a while (negCache); last_used_at is written by the periodic refresh only.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limits of a publishable key (mirrored by CHECK constraints on site_keys).
const (
	MaxKeyName        = 100
	MaxAllowedOrigins = 20
	maxOrigin         = 255
)

// ErrInvalidKey wraps every key validation error; ErrKeyNotFound means no unrevoked key with that id on the site.
var (
	ErrInvalidKey  = errors.New("invalid key")
	ErrKeyNotFound = errors.New("key not found")
)

// Key is a publishable key of a site: public by design (page source, app binaries), identified by its SHA-256 hash.
// The plaintext is shown once at creation.
type Key struct {
	ID             int64      `json:"id"`
	SiteID         uint32     `json:"-"`
	OrgID          uint32     `json:"-"`
	Name           string     `json:"name" doc:"Display name, e.g. Website snippet or iOS app."`
	Last4          string     `json:"last4" doc:"The last four characters of the key."`
	AllowedOrigins []string   `json:"allowed_origins" nullable:"false" doc:"Origins (scheme://host[:port]) browsers may send events with this key from; other Origin headers are dropped (reason key_origin). Requests without an Origin header (apps, servers) are accepted. Empty: any origin."`
	CreatedAt      time.Time  `json:"created_at"`
	CreatedBy      int64      `json:"created_by" doc:"User id of the creator; 0 if unknown or deleted."`
	LastUsedAt     *time.Time `json:"last_used_at" doc:"When an event last arrived with the key (updated at most once per minute); null if never."`
	RevokedAt      *time.Time `json:"revoked_at" doc:"When the key was revoked; null while active."`
	Hash           string     `json:"-"` // hex SHA-256 of the plaintext
}

// AllowsOrigin reports whether a browser request with Origin header origin may use the key: always without an
// Origin header (apps, servers) or without allowed origins.
func (k Key) AllowsOrigin(origin string) bool {
	if origin == "" || len(k.AllowedOrigins) == 0 {
		return true
	}
	origin = strings.ToLower(origin)
	return slices.Contains(k.AllowedOrigins, origin)
}

// NormalizeKey trims the name and normalises the allowed origins (lower case, no trailing slash, no default port, as
// browsers send them in Origin; duplicates dropped) and checks them; errors wrap ErrInvalidKey.
func NormalizeKey(name *string, origins []string) ([]string, error) {
	*name = strings.TrimSpace(*name)
	if *name == "" || utf8.RuneCountInString(*name) > MaxKeyName {
		return nil, fmt.Errorf("%w: name must be 1 to %d characters", ErrInvalidKey, MaxKeyName)
	}
	out := make([]string, 0, len(origins))
	for _, o := range origins {
		o = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o)), "/")
		if o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" || len(o) > maxOrigin {
			return nil, fmt.Errorf("%w: %q is not an origin such as https://www.example.com", ErrInvalidKey, o)
		}
		if p := u.Port(); p == "" || (u.Scheme == "https" && p == "443") || (u.Scheme == "http" && p == "80") {
			o = strings.TrimSuffix(o, ":"+p)
		}
		if !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	if len(out) > MaxAllowedOrigins {
		return nil, fmt.Errorf("%w: at most %d allowed origins", ErrInvalidKey, MaxAllowedOrigins)
	}
	return out, nil
}

// IngestToken is the effective ingest right of an active service token: the sites of its org it may write events
// for (ingest:write, recomputed from its scopes, site list and service account at every refresh).
type IngestToken struct {
	ID    int64
	OrgID uint32
	Sites []uint32
}

// Covers reports whether the token may write events for site id.
func (t IngestToken) Covers(id uint32) bool {
	return slices.Contains(t.Sites, id)
}

// Credentials are the active keys and ingest tokens by hex SHA-256 of their plaintext.
type Credentials struct {
	Keys   map[string]Key
	Tokens map[string]IngestToken
}

// Usage lists the keys and tokens the collector saw since the last refresh (their last_used_at is updated then).
type Usage struct {
	Keys, Tokens []int64
}

// CredentialLoader loads the credentials for the loaded sites.
type CredentialLoader func(ctx context.Context, sites []Site) (Credentials, error)

// UsageRecorder stores the usage seen since the previous periodic refresh (last_used_at). It runs only in Run, never
// on a request.
type UsageRecorder func(ctx context.Context, used Usage)

// UseCredentials makes the registry load ingest credentials with every refresh and record their usage with every
// periodic one. Call before the first Refresh.
func (r *Registry) UseCredentials(load CredentialLoader, record UsageRecorder) *Registry {
	r.loadCreds, r.recordUsage = load, record
	return r
}

// Key returns the active publishable key with hash; on a miss it reloads the credentials first (rate-limited like
// Lookup), so a key created a moment ago works at once. A hash that a reload did not find is remembered (unknownTTL),
// so a revoked key in old app builds or forged keys do not reload again and again.
func (r *Registry) Key(ctx context.Context, hash string) (Key, bool) {
	return credential(ctx, r, hash, func(c Credentials) (Key, bool) { k, ok := c.Keys[hash]; return k, ok })
}

// IngestToken returns the ingest right of the active service token with hash, reloading on a miss like Key.
func (r *Registry) IngestToken(ctx context.Context, hash string) (IngestToken, bool) {
	return credential(ctx, r, hash, func(c Credentials) (IngestToken, bool) { t, ok := c.Tokens[hash]; return t, ok })
}

func credential[T any](ctx context.Context, r *Registry, hash string, get func(Credentials) (T, bool)) (T, bool) {
	read := func() (T, bool) {
		r.mu.RLock()
		defer r.mu.RUnlock()
		return get(r.creds)
	}
	if v, ok := read(); ok || r.unknown.has(hash, time.Now()) {
		return v, ok
	}
	reloaded := r.refreshOnMiss(ctx, true)
	v, ok := read()
	if !ok && reloaded {
		r.unknown.add(hash, time.Now())
	}
	return v, ok
}

// refreshCreds reloads only the credentials, for the sites already loaded, the trashed ones included as Refresh does.
func (r *Registry) refreshCreds(ctx context.Context) error {
	if r.loadCreds == nil {
		return nil
	}
	list := r.AllSites()
	r.mu.RLock()
	for _, s := range r.trashed {
		list = append(list, s)
	}
	r.mu.RUnlock()
	creds, err := r.loadCreds(ctx, list)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.creds = creds
	r.mu.Unlock()
	r.unknown.forget(creds)
	return nil
}

// MarkUsed records that a key (or, with token true, an ingest token) was used; the next periodic refresh stores it.
func (r *Registry) MarkUsed(id int64, token bool) {
	r.usedMu.Lock()
	defer r.usedMu.Unlock()
	if r.used == nil {
		r.used = map[[2]int64]bool{}
	}
	kind := int64(0)
	if token {
		kind = 1
	}
	r.used[[2]int64{kind, id}] = true
}

// storeUsage hands the usage recorded since the last call to the UsageRecorder.
func (r *Registry) storeUsage(ctx context.Context) {
	if r.recordUsage == nil {
		return
	}
	r.usedMu.Lock()
	var u Usage
	for k := range r.used {
		if k[0] == 1 {
			u.Tokens = append(u.Tokens, k[1])
		} else {
			u.Keys = append(u.Keys, k[1])
		}
	}
	r.used = nil
	r.usedMu.Unlock()
	if len(u.Keys)+len(u.Tokens) > 0 {
		r.recordUsage(ctx, u)
	}
}

// Bounds of the registry's memory of unknown credential hashes (negCache).
const (
	unknownTTL = 10 * time.Minute
	unknownMax = 10_000
)

// negCache remembers credential hashes a reload did not find, for unknownTTL and at most unknownMax of them (the
// oldest is evicted first). Every refresh forgets the hashes it finds, so a token that gains ingest:write works again
// within the refresh interval.
type negCache struct {
	mu sync.Mutex
	at map[string]time.Time
	q  []negEntry // insertion order, hence expiry order; may hold entries already forgotten
}

type negEntry struct {
	hash string
	at   time.Time
}

func (c *negCache) has(hash string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.at[hash]
	return ok && now.Sub(at) < unknownTTL
}

func (c *negCache) add(hash string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at == nil {
		c.at = map[string]time.Time{}
	}
	for len(c.q) > 0 && (len(c.q) >= unknownMax || now.Sub(c.q[0].at) >= unknownTTL) {
		if e := c.q[0]; c.at[e.hash].Equal(e.at) {
			delete(c.at, e.hash)
		}
		c.q = c.q[1:]
	}
	c.at[hash] = now
	c.q = append(c.q, negEntry{hash, now})
}

// forget drops the hashes that creds holds.
func (c *negCache) forget(creds Credentials) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for h := range c.at {
		_, key := creds.Keys[h]
		_, tok := creds.Tokens[h]
		if key || tok {
			delete(c.at, h)
		}
	}
}
