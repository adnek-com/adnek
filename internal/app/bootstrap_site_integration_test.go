//go:build integration

package app

import (
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// I-11: ADNEK_BOOTSTRAP_SITE_* creates the first website once, also when several replicas start together, and never
// again once the organization has a website (here: after it was renamed and after it went to the trash).
func TestBootstrapSite(t *testing.T) {
	ctx := t.Context()
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, err := pgc.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	sys := authz.System(ctx)
	db, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &audit.Writer{Store: db, Log: log}

	cfg := config.Config{PostgresURL: pgURL, AdminOrg: "Sprona", BootstrapSiteDomain: "WWW.Example.com",
		BootstrapSiteTrackingHost: "t.example.com", BootstrapSiteAllowedHosts: []string{"timer.example.net", " localhost "},
		BootstrapSiteTimezone: "Europe/Berlin", BootstrapSiteCurrency: "chf"}
	admin := []string{"analytics.example.org"}

	// Invalid input fails before anything is written.
	bad := cfg
	bad.BootstrapSiteTrackingHost = "analytics.example.org"
	if _, err := bootstrapSite(sys, bad, db, w, admin, log); err == nil {
		t.Fatal("tracking host = admin host accepted")
	}
	bad = cfg
	bad.BootstrapSiteAllowedHosts = []string{"not a host!"}
	if _, err := bootstrapSite(sys, bad, db, w, admin, log); err == nil {
		t.Fatal("invalid allowed host accepted")
	}
	if n, err := db.CountOrgs(sys); err != nil || n != 0 {
		t.Fatalf("orgs after refused input = %d, %v; want 0", n, err)
	}

	// Three replicas start at once: one site, one org.
	var wg sync.WaitGroup
	var mu sync.Mutex
	made := 0
	for range 3 {
		wg.Go(func() {
			created, err := bootstrapSite(sys, cfg, db, w, admin, log)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			if created {
				made++
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	orgs, err := db.AuditOrgs(sys)
	if err != nil || len(orgs) != 1 || orgs[0].Name != "Sprona" || made != 1 {
		t.Fatalf("orgs = %v, %v; created %d times; want one org Sprona, created once", orgs, err, made)
	}
	org := orgs[0].ID
	websites := func() []sites.Site {
		all, err := db.ListSitesByOrg(sys, org)
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(all, func(s sites.Site) bool { return s.Kind == sites.KindGroup })
	}
	got := websites()
	if len(got) != 1 {
		t.Fatalf("websites = %+v; want 1", got)
	}
	s := got[0]
	if s.Name != "www.example.com" || s.Domain != "www.example.com" || s.TrackingHost != "t.example.com" || !s.TrackingHostVerified ||
		s.Timezone != "Europe/Berlin" || s.Currency != "CHF" {
		t.Errorf("site = %+v", s)
	}
	p, err := db.GetPrivacy(sys, org, s.ID)
	if err != nil || !slices.Equal(p.AllowedHosts, []string{"timer.example.net", "localhost"}) {
		t.Errorf("allowed hosts = %v, %v", p.AllowedHosts, err)
	}

	// Idempotent: a renamed site is not recreated, nor is one in the trash.
	s.Name = "Renamed"
	if _, err := db.UpdateSite(sys, org, s); err != nil {
		t.Fatal(err)
	}
	if created, err := bootstrapSite(sys, cfg, db, w, admin, log); err != nil || created {
		t.Fatalf("second start: created %v, %v", created, err)
	}
	if err := db.TrashSite(sys, org, s.ID); err != nil {
		t.Fatal(err)
	}
	if created, err := bootstrapSite(sys, cfg, db, w, admin, log); err != nil || created || len(websites()) != 0 {
		t.Fatalf("with the site in the trash: created %v, %v", created, err)
	}

	// More than one organization: ambiguous, nothing happens.
	if _, err := db.CreateOrg(sys, "Other"); err != nil {
		t.Fatal(err)
	}
	if err := db.RestoreSite(sys, org, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSite(sys, org, s.ID); err != nil {
		t.Fatal(err)
	}
	if created, err := bootstrapSite(sys, cfg, db, w, admin, log); err != nil || created {
		t.Fatalf("two orgs: created %v, %v", created, err)
	}
}
