//go:build integration

package postgres

import (
	"database/sql"
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestSiteKeysMigration applies 00100 to data of the previous release, checks that every site keeps accepting events
// without a key and keeps its privacy settings, that a privacy update of a pod of the previous release leaves the new
// column alone, and then the key store, the switch and the ingest token registry query on top.
func TestSiteKeysMigration(t *testing.T) {
	ctx := authz.System(t.Context())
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
	sqlDB, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	fsys, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 86); err != nil {
		t.Fatal(err)
	}
	var org, site int64
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ('Acme') RETURNING id`).Scan(&org); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, consent_mode, allowed_hosts)
		VALUES ($1, 'Shop', 'shop.example', 'UTC', 'EUR', 'website', '{behavior}', 'required', '{staging.example}') RETURNING id`, org).Scan(&site); err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	orgID, siteID := uint32(org), uint32(site)
	pr, err := db.GetPrivacy(ctx, orgID, siteID)
	if err != nil || !pr.AcceptWithoutKey || pr.ConsentMode != sites.ConsentRequired || !slices.Equal(pr.AllowedHosts, []string{"staging.example"}) {
		t.Fatalf("after 00100: %+v, %v", pr, err)
	}
	// A pod of the previous release writes the privacy settings with its own column list.
	pr.AcceptWithoutKey = false
	if _, err := db.UpdatePrivacy(ctx, orgID, siteID, pr); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE sites SET respect_dnt = false, consent_mode = 'optional' WHERE id = $1`, site); err != nil {
		t.Fatal(err)
	}
	if pr, _ = db.GetPrivacy(ctx, orgID, siteID); pr.AcceptWithoutKey || pr.RespectDNT {
		t.Errorf("old pod update: %+v", pr)
	}
	reg, err := db.ListSitesWithPrivacy(ctx)
	if err != nil || len(reg) != 1 || reg[0].Privacy.AcceptWithoutKey {
		t.Errorf("registry: %+v, %v", reg, err)
	}

	// Keys.
	u, err := db.CreateUser(ctx, iam.User{Email: "ana@example.com", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	plain := iam.NewToken(iam.PrefixPublishable)
	k, err := db.CreateSiteKey(ctx, sites.Key{OrgID: orgID, SiteID: siteID, Name: "Web", Hash: iam.HashToken(plain),
		Last4: plain[50:], AllowedOrigins: []string{"https://shop.example"}, CreatedBy: u.ID})
	if err != nil || k.ID == 0 || k.CreatedBy != u.ID || k.LastUsedAt != nil {
		t.Fatalf("create: %+v, %v", k, err)
	}
	other, _ := db.CreateOrg(ctx, "Other")
	if _, err := db.CreateSiteKey(ctx, sites.Key{OrgID: other.ID, SiteID: siteID, Name: "x", Hash: iam.HashToken("x"), Last4: "abcd"}); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("key on another org's site: %v", err)
	}
	k.Name, k.AllowedOrigins = "Website", nil
	if k, err = db.UpdateSiteKey(ctx, k); err != nil || k.Name != "Website" || len(k.AllowedOrigins) != 0 {
		t.Errorf("update: %+v, %v", k, err)
	}
	active, err := db.ActiveSiteKeys(ctx)
	if got := active[iam.HashToken(plain)]; err != nil || got.ID != k.ID || got.SiteID != siteID || got.OrgID != orgID {
		t.Errorf("active: %+v, %v", active, err)
	}
	if err := db.TouchSiteKeys(ctx, []int64{k.ID}); err != nil {
		t.Fatal(err)
	}
	list, err := db.ListSiteKeys(ctx, orgID, siteID)
	if err != nil || len(list) != 1 || list[0].LastUsedAt == nil {
		t.Errorf("list: %+v, %v", list, err)
	}
	if keys, _ := db.ListSiteKeys(ctx, other.ID, siteID); len(keys) != 0 {
		t.Errorf("another org lists %v", keys)
	}
	if err := db.RevokeSiteKey(ctx, orgID, siteID, k.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeSiteKey(ctx, orgID, siteID, k.ID); !errors.Is(err, sites.ErrKeyNotFound) {
		t.Errorf("revoke twice: %v", err)
	}
	if _, err := db.UpdateSiteKey(ctx, k); !errors.Is(err, sites.ErrKeyNotFound) {
		t.Errorf("update revoked: %v", err)
	}
	if active, _ = db.ActiveSiteKeys(ctx); len(active) != 0 {
		t.Errorf("revoked key still active: %v", active)
	}

	// Ingest tokens: only active service tokens with ingest:write (or a legacy ingest scope) reach the registry.
	sa, err := db.CreateServiceAccount(ctx, iam.ServiceAccount{OrgID: orgID, Name: "backend", Kind: "integration", Role: authz.RoleAdmin, CreatedBy: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string, scopes ...authz.Permission) iam.Token {
		t.Helper()
		tok, err := db.CreateToken(ctx, iam.Token{OrgID: orgID, Name: name, Kind: iam.TokenKindService, ServiceAccountID: sa.ID,
			Hash: iam.HashToken(name), Last4: "abcd", Scopes: scopes, CreatedBy: u.ID})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	ing := mk("ingest", authz.IngestWrite)
	mk("stats", authz.StatsRead)
	revoked := mk("revoked", authz.IngestWrite)
	if err := db.RevokeToken(ctx, orgID, revoked.ID); err != nil {
		t.Fatal(err)
	}
	toks, err := db.IngestTokens(ctx)
	if err != nil || len(toks) != 1 || toks[0].ID != ing.ID || !toks[0].OwnerActive || toks[0].Hash != iam.HashToken("ingest") {
		t.Fatalf("ingest tokens: %+v, %v", toks, err)
	}
	svc, err := iam.New(db, iam.Config{})
	if err != nil {
		t.Fatal(err)
	}
	grants, err := svc.IngestTokens(ctx, map[uint32][]uint32{orgID: {siteID}})
	if err != nil || len(grants) != 1 || !slices.Equal(grants[0].SiteIDs, []uint32{siteID}) {
		t.Errorf("grants: %+v, %v", grants, err)
	}
	if err := svc.TouchTokens(ctx, []int64{ing.ID}); err != nil {
		t.Fatal(err)
	}
	var used *time.Time
	if err := sqlDB.QueryRowContext(ctx, `SELECT last_used_at FROM api_tokens WHERE id = $1`, ing.ID).Scan(&used); err != nil || used == nil {
		t.Errorf("token last used: %v, %v", used, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE service_accounts SET disabled_at = now() WHERE id = $1`, sa.ID); err != nil {
		t.Fatal(err)
	}
	if toks, _ = db.IngestTokens(ctx); len(toks) != 1 || toks[0].OwnerActive {
		t.Errorf("disabled account: %+v", toks)
	}
}
