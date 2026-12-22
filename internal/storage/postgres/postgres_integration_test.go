//go:build integration

package postgres

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
)

func setup(t *testing.T) (context.Context, string, *DB) {
	t.Helper()
	ctx := t.Context()
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent migrations (several pods starting at once) must serialise on the session lock.
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { errs[i] = Migrate(ctx, url) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return authz.System(ctx), url, db // tests act as the operator: every org (row-level security)
}

func TestIntegration(t *testing.T) {
	ctx, url, db := setup(t)

	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}

	t.Run("orgs and sites", func(t *testing.T) {
		org, err := db.CreateOrg(ctx, "Acme")
		if err != nil || org.ID == 0 || org.Name != "Acme" || org.CreatedAt.IsZero() {
			t.Fatalf("CreateOrg = %+v, %v", org, err)
		}
		other, err := db.CreateOrg(ctx, "Other")
		if err != nil {
			t.Fatal(err)
		}
		s, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example.com", "", "")
		if err != nil || s.ID == 0 || s.OrgID != org.ID || s.Timezone != "UTC" || s.Currency != "EUR" {
			t.Fatalf("CreateSite = %+v, %v", s, err)
		}
		blog, err := db.CreateSite(ctx, other.ID, "Blog", "blog.example.com", "Europe/Berlin", "USD")
		if err != nil || blog.Currency != "USD" {
			t.Fatalf("CreateSite(USD) = %+v, %v", blog, err)
		}
		for _, tc := range []struct{ tz, currency string }{
			{"Mars/Olympus", "EUR"}, {"UTC", "XYZ"}, {"UTC", "EURO"}, // "eur" is normalised to EUR (sites.Normalize)
		} {
			if _, err := db.CreateSite(ctx, org.ID, "Bad", "bad.example.com", tc.tz, tc.currency); err == nil {
				t.Errorf("CreateSite(tz=%q, currency=%q) accepted", tc.tz, tc.currency)
			}
		}
		if _, err := db.Pool.Exec(ctx, "INSERT INTO sites (org_id, name, domain, currency) VALUES ($1, 'x', 'x', 'eu')", org.ID); err == nil {
			t.Error("CHECK constraint accepted malformed currency")
		}
		if _, err := db.CreateSite(ctx, 999999, "X", "x.example.com", "UTC", ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown org: err=%v, want ErrNotFound", err)
		}

		all, err := db.ListSites(ctx)
		all = ownSites(all)
		if err != nil || len(all) != 2 {
			t.Fatalf("ListSites = %v, %v", all, err)
		}
		mine, err := db.ListSitesByOrg(ctx, org.ID)
		mine = ownSites(mine)
		if err != nil || len(mine) != 1 || mine[0] != s {
			t.Fatalf("ListSitesByOrg = %v, %v", mine, err)
		}

		if name, err := db.OrgName(ctx, org.ID); err != nil || name != "Acme" {
			t.Errorf("OrgName = %q, %v", name, err)
		}
		if _, err := db.OrgName(ctx, 999999); !errors.Is(err, ErrNotFound) {
			t.Errorf("OrgName(unknown) err=%v, want ErrNotFound", err)
		}
	})

	t.Run("api tokens", func(t *testing.T) {
		org, err := db.CreateOrg(ctx, "Tokens")
		if err != nil {
			t.Fatal(err)
		}
		plain, tok, err := db.CreateAPIToken(ctx, org.ID, "ci", []string{"read:stats"})
		if err != nil || !tokenRe.MatchString(plain) || tok.OrgID != org.ID || tok.ExpiresAt != nil {
			t.Fatalf("CreateAPIToken = %q %+v %v", plain, tok, err)
		}
		got, err := db.LookupAPIToken(ctx, plain)
		if err != nil || got.ID != tok.ID || !slices.Equal(got.Scopes, []string{"read:stats"}) {
			t.Fatalf("LookupAPIToken = %+v, %v", got, err)
		}
		var hash string
		if err := db.Pool.QueryRow(ctx, "SELECT token_hash FROM api_tokens WHERE id = $1", tok.ID).Scan(&hash); err != nil || hash != hashToken(plain) {
			t.Fatalf("stored hash %q, %v", hash, err)
		}

		other, _, err := newToken()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.LookupAPIToken(ctx, other); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown token: err=%v", err)
		}
		if _, err := db.Pool.Exec(ctx, "UPDATE api_tokens SET expires_at = now() - interval '1 second' WHERE id = $1", tok.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.LookupAPIToken(ctx, plain); !errors.Is(err, ErrNotFound) {
			t.Errorf("expired token: err=%v", err)
		}
		if _, _, err := db.CreateAPIToken(ctx, org.ID, "noscopes", nil); err != nil {
			t.Errorf("nil scopes: %v", err)
		}
	})

	t.Run("daily salt race", func(t *testing.T) {
		day := time.Date(2026, 3, 10, 15, 0, 0, 0, time.UTC)
		if _, err := db.DailySalt(ctx, day.AddDate(0, 0, -5)); err != nil {
			t.Fatal(err)
		}

		salts := make([][]byte, 20)
		errs := make([]error, len(salts))
		var wg sync.WaitGroup
		for i := range salts {
			wg.Go(func() { salts[i], errs[i] = db.DailySalt(ctx, day) })
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		for _, s := range salts {
			if len(s) != 32 || !bytes.Equal(s, salts[0]) {
				t.Fatalf("salts differ or wrong length: %x vs %x", s, salts[0])
			}
		}
		var old int
		if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM daily_salts WHERE day < $1", day.AddDate(0, 0, -2)).Scan(&old); err != nil || old != 0 {
			t.Errorf("old salts kept: %d, %v", old, err)
		}
	})
}
