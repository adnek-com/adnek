package sites

// Ingest credentials (docs/tracking/server-side.md): publishable keys (adkw_…, one site each, public) and service
// tokens with ingest:write (adks_…, secret). The collector checks both against the registry in memory, without a
// database lookup per request; the registry reloads them with the sites (ADNEK_SITE_REFRESH_INTERVAL), so a revoked
// key or token stops working within that interval.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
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

// NormalizeKey trims the name and normalises the allowed origins in place (lower case, no trailing slash, duplicates
// dropped) and checks them; errors wrap ErrInvalidKey.
func NormalizeKey(name *string, origins []string) ([]string, error) {
	*name = strings.TrimSpace(*name)
	if *name == "" || utf8.RuneCountInString(*name) > MaxKeyName {
		return nil, fmt.Errorf("%w: name must be 1 to %d characters", ErrInvalidKey, MaxKeyName)
	}
	out := make([]string, 0, len(origins))
	for _, o := range origins {
		o = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o)), "/")
		if o == "" || slices.Contains(out, o) {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" || len(o) > maxOrigin {
			return nil, fmt.Errorf("%w: %q is not an origin such as https://www.example.com", ErrInvalidKey, o)
		}
		out = append(out, o)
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

// CredentialLoader loads the credentials for the freshly loaded sites, after recording usage.
type CredentialLoader func(ctx context.Context, sites []Site, used Usage) (Credentials, error)

// UseCredentials makes the registry load ingest credentials with every refresh. Call before the first Refresh.
func (r *Registry) UseCredentials(load CredentialLoader) *Registry {
	r.loadCreds = load
	return r
}

// Key returns the active publishable key with hash; on a miss it reloads first (rate-limited like Lookup), so a key
// created a moment ago works at once.
func (r *Registry) Key(ctx context.Context, hash string) (Key, bool) {
	get := func() (Key, bool) {
		r.mu.RLock()
		defer r.mu.RUnlock()
		k, ok := r.creds.Keys[hash]
		return k, ok
	}
	if k, ok := get(); ok {
		return k, true
	}
	r.refreshOnMiss(ctx)
	return get()
}

// IngestToken returns the ingest right of the active service token with hash, reloading on a miss like Key.
func (r *Registry) IngestToken(ctx context.Context, hash string) (IngestToken, bool) {
	get := func() (IngestToken, bool) {
		r.mu.RLock()
		defer r.mu.RUnlock()
		t, ok := r.creds.Tokens[hash]
		return t, ok
	}
	if t, ok := get(); ok {
		return t, true
	}
	r.refreshOnMiss(ctx)
	return get()
}

// MarkUsed records that a key (or, with token true, an ingest token) was used; the next refresh stores it.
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

// takeUsage returns and forgets the recorded usage.
func (r *Registry) takeUsage() Usage {
	r.usedMu.Lock()
	defer r.usedMu.Unlock()
	var u Usage
	for k := range r.used {
		if k[0] == 1 {
			u.Tokens = append(u.Tokens, k[1])
		} else {
			u.Keys = append(u.Keys, k[1])
		}
	}
	r.used = nil
	return u
}

// restoreUsage records u again after a failed refresh.
func (r *Registry) restoreUsage(u Usage) {
	for _, id := range u.Keys {
		r.MarkUsed(id, false)
	}
	for _, id := range u.Tokens {
		r.MarkUsed(id, true)
	}
}
