package sites

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestNormalizeKey(t *testing.T) {
	name := "  Website  "
	got, err := NormalizeKey(&name, []string{"https://WWW.Example.com/", " http://localhost:5173 ", "https://www.example.com", ""})
	if err != nil || name != "Website" || !slices.Equal(got, []string{"https://www.example.com", "http://localhost:5173"}) {
		t.Fatalf("got %q %v %v", name, got, err)
	}
	// Default ports are dropped (browsers never send them in Origin), other ports kept; host and scheme lower-cased.
	got, err = NormalizeKey(&name, []string{"HTTPS://X.Example:443", "https://x.example", "http://x.example:80/", "https://x.example:8443",
		"http://x.example:443", "https://[::1]:443", "https://y.example:"})
	if want := []string{"https://x.example", "http://x.example", "https://x.example:8443", "http://x.example:443", "https://[::1]",
		"https://y.example"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("ports: %v %v, want %v", got, err, want)
	}
	if !(Key{AllowedOrigins: got}).AllowsOrigin("https://x.example") {
		t.Error("the browser's origin does not match a key saved with :443")
	}
	for _, bad := range []string{"www.example.com", "https://x.example/path", "ftp://x.example", "https://u@x.example", "https://x.example?q=1"} {
		n := "k"
		if _, err := NormalizeKey(&n, []string{bad}); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	empty := " "
	if _, err := NormalizeKey(&empty, nil); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("empty name: %v", err)
	}
	many := make([]string, MaxAllowedOrigins+1)
	for i := range many {
		many[i] = "https://a" + string(rune('a'+i)) + ".example"
	}
	n := "k"
	if _, err := NormalizeKey(&n, many); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("too many origins: %v", err)
	}
}

func TestKeyAllowsOrigin(t *testing.T) {
	open := Key{}
	limited := Key{AllowedOrigins: []string{"https://www.example.com"}}
	switch {
	case !open.AllowsOrigin("https://evil.example"):
		t.Error("a key without allowed origins takes any origin")
	case !limited.AllowsOrigin(""):
		t.Error("requests without Origin (apps, servers) pass")
	case !limited.AllowsOrigin("https://WWW.example.com"):
		t.Error("origins compare case-insensitively")
	case limited.AllowsOrigin("https://evil.example"), limited.AllowsOrigin("null"):
		t.Error("an unlisted origin passed")
	}
}

func TestRegistryCredentials(t *testing.T) {
	siteLoads, credLoads, fail := 0, 0, false
	var seen []Usage
	creds := Credentials{Keys: map[string]Key{"kh": {ID: 3, SiteID: 1}},
		Tokens: map[string]IngestToken{"th": {ID: 4, OrgID: 9, Sites: []uint32{1}}}}
	reg := NewRegistry(func(context.Context) ([]Site, error) {
		siteLoads++
		return []Site{{ID: 1, OrgID: 9}}, nil
	}, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil))).UseCredentials(
		func(_ context.Context, list []Site) (Credentials, error) {
			credLoads++
			if fail {
				return Credentials{}, errors.New("db down")
			}
			if len(list) != 1 {
				t.Errorf("sites %v", list)
			}
			return creds, nil
		},
		func(_ context.Context, used Usage) { seen = append(seen, used) })
	ctx := context.Background()
	if err := reg.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if k, ok := reg.Key(ctx, "kh"); !ok || k.ID != 3 {
		t.Errorf("key %v %v", k, ok)
	}
	if tk, ok := reg.IngestToken(ctx, "th"); !ok || !tk.Covers(1) || tk.Covers(2) {
		t.Errorf("token %v %v", tk, ok)
	}
	// A miss reloads only the credentials (rate-limited), so a key created a moment ago works at once.
	if _, ok := reg.Key(ctx, "nope"); ok || credLoads != 2 || siteLoads != 1 {
		t.Errorf("miss: cred loads %d, site loads %d", credLoads, siteLoads)
	}
	// The same unknown hash does not reload again, also once the miss interval has passed.
	reg.lastMiss = time.Time{}
	if _, ok := reg.Key(ctx, "nope"); ok || credLoads != 2 {
		t.Errorf("unknown hash reloaded: cred loads %d", credLoads)
	}
	// A failed reload remembers nothing.
	fail = true
	if _, ok := reg.IngestToken(ctx, "later"); ok || credLoads != 3 {
		t.Errorf("failed reload: cred loads %d", credLoads)
	}
	if err := reg.Refresh(ctx); err == nil {
		t.Fatal("refresh error swallowed")
	}
	if _, ok := reg.Key(ctx, "kh"); !ok {
		t.Error("a failed refresh dropped the credentials")
	}
	fail = false
	reg.lastMiss = time.Time{}
	creds.Tokens["later"] = IngestToken{ID: 5, OrgID: 9, Sites: []uint32{1}}
	if _, ok := reg.IngestToken(ctx, "later"); !ok {
		t.Error("a hash whose reload failed is not remembered as unknown")
	}
	// A refresh that finds a remembered hash forgets it (a token that gained ingest:write).
	creds.Keys["nope"] = Key{ID: 6, SiteID: 1}
	if err := reg.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Key(ctx, "nope"); !ok {
		t.Error("refresh kept a found hash unknown")
	}
	delete(creds.Keys, "nope")

	// Usage is stored by the periodic refresh only, once per id; requests and on-demand refreshes never write.
	reg.MarkUsed(3, false)
	reg.MarkUsed(3, false)
	reg.MarkUsed(4, true)
	reg.lastMiss = time.Time{}
	reg.Key(ctx, "other")
	if err := reg.Refresh(ctx); err != nil || len(seen) != 0 {
		t.Fatalf("usage stored outside the periodic refresh: %+v %v", seen, err)
	}
	reg.storeUsage(ctx)
	if len(seen) != 1 || !slices.Equal(seen[0].Keys, []int64{3}) || !slices.Equal(seen[0].Tokens, []int64{4}) {
		t.Errorf("usage %+v", seen)
	}
	reg.storeUsage(ctx)
	if len(seen) != 1 {
		t.Errorf("empty usage recorded: %+v", seen)
	}
}

// A site in the trash: the registry knows it, so a lookup of it never reloads the sites (its traffic would reload them
// every MissRefreshInterval for 30 days), and the credentials-only reload keeps it, so its ingest tokens stay valid and
// its events are dropped (site_deleted) instead of answering 401 and flapping against the full refresh.
func TestRegistryTrashedSite(t *testing.T) {
	siteLoads := 0
	reg := NewRegistry(func(context.Context) ([]Site, error) {
		siteLoads++
		return []Site{{ID: 1, OrgID: 9}, {ID: 2, OrgID: 9, Trashed: true}}, nil
	}, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil))).UseCredentials(
		func(_ context.Context, list []Site) (Credentials, error) {
			c := Credentials{Tokens: map[string]IngestToken{}}
			for _, s := range list {
				c.Tokens[fmt.Sprint("t", s.ID)] = IngestToken{ID: int64(s.ID), OrgID: s.OrgID, Sites: []uint32{s.ID}}
			}
			return c, nil
		}, nil)
	ctx := context.Background()
	if err := reg.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		reg.lastMiss = time.Time{}
		if _, ok := reg.Lookup(ctx, 2); ok || !reg.Trashed(2) {
			t.Error("a trashed site was looked up")
		}
	}
	if siteLoads != 1 {
		t.Errorf("lookups of a trashed site reloaded the sites %d times", siteLoads-1)
	}
	reg.lastMiss = time.Time{}
	if _, ok := reg.Key(ctx, "unknown"); ok { // a credentials-only reload
		t.Fatal("unknown key")
	}
	if tok, ok := reg.IngestToken(ctx, "t2"); !ok || !tok.Covers(2) {
		t.Errorf("the credentials-only reload dropped the token of a trashed site: %v %v", tok, ok)
	}
}

func TestNegCacheBounds(t *testing.T) {
	var c negCache
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	c.add("old", now)
	if !c.has("old", now.Add(unknownTTL-time.Second)) || c.has("old", now.Add(unknownTTL)) {
		t.Error("ttl")
	}
	for i := range unknownMax {
		c.add(strconv.Itoa(i), now.Add(time.Second))
	}
	if len(c.at) != unknownMax || len(c.q) != unknownMax || c.has("old", now.Add(time.Second)) || !c.has("0", now.Add(time.Second)) {
		t.Errorf("cap: %d entries, %d queued", len(c.at), len(c.q))
	}
	c.add("new", now.Add(2*time.Second))
	if len(c.at) != unknownMax || c.has("0", now.Add(2*time.Second)) || !c.has("new", now.Add(2*time.Second)) {
		t.Errorf("oldest not evicted: %d entries", len(c.at))
	}
	c.add("late", now.Add(unknownTTL+2*time.Second)) // everything else expired: swept on insert
	if len(c.at) != 1 || len(c.q) != 1 {
		t.Errorf("expired entries kept: %d entries, %d queued", len(c.at), len(c.q))
	}
}
