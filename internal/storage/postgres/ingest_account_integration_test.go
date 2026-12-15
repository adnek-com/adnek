//go:build integration

package postgres

import (
	"database/sql"
	"io/fs"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestIntegrationIngestServiceAccount (IT-5): the ingest service account of approved MCP requests is found by its mark,
// not its name (a person's account of that name keeps it), concurrent first approvals create exactly one, and it is a
// Member with Site admin on each site it got a token for.
func TestIntegrationIngestServiceAccount(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	shop, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "Shop", Domain: "shop.example"})
	blog, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "Blog", Domain: "blog.example"})
	mine, err := db.CreateServiceAccount(ctx, iam.ServiceAccount{OrgID: org.ID, Name: "Server-side tracking", Kind: "integration", Role: authz.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	want := iam.ServiceAccount{OrgID: org.ID, Name: "Server-side tracking", Description: "d", Kind: "integration", Role: authz.RoleMember}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		ids     = map[int64]bool{}
		created int
	)
	for range 8 {
		wg.Go(func() {
			sa, c, err := db.EnsureIngestServiceAccount(ctx, want, shop.ID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				t.Error(err)
				return
			}
			ids[sa.ID] = true
			if c {
				created++
			}
		})
	}
	wg.Wait()
	if len(ids) != 1 || created != 1 || ids[mine.ID] {
		t.Fatalf("concurrent first approvals: accounts %v, created %d (a person's account %d)", ids, created, mine.ID)
	}
	sa, c, err := db.EnsureIngestServiceAccount(ctx, want, blog.ID)
	if err != nil || c || !ids[sa.ID] || sa.Name != "Server-side tracking (MCP)" || sa.Role != authz.RoleMember {
		t.Fatalf("second site: %+v created %v, %v", sa, c, err)
	}
	g, _, err := db.ServiceAccountGrants(ctx, sa.ID)
	if err != nil || g.Sites[shop.ID].Role != authz.SiteRoleAdmin || g.Sites[blog.ID].Role != authz.SiteRoleAdmin || len(g.Sites) != 2 {
		t.Errorf("grants = %+v, %v", g, err)
	}
	if got, _ := db.ServiceAccountByID(ctx, org.ID, mine.ID); got.Role != authz.RoleViewer || got.Name != "Server-side tracking" {
		t.Errorf("a person's account changed: %+v", got)
	}
}

// TestIngestServiceAccountMigration: the account approvals created before the mark (by name, as Admin) is marked and
// gets Site admin on the sites of its tokens; a person's account of another description is left alone.
func TestIngestServiceAccountMigration(t *testing.T) {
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
	names, _ := fs.Glob(fsys, "*_ingest_service_account.sql")
	if len(names) != 1 {
		t.Fatalf("migration files %v", names)
	}
	version, _ := strconv.ParseInt(strings.SplitN(names[0], "_", 2)[0], 10, 64)
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, version-1); err != nil {
		t.Fatal(err)
	}
	var org, site, gone int
	var approved, person int64
	q := func(dst any, query string, args ...any) {
		t.Helper()
		if err := sqlDB.QueryRowContext(ctx, query, args...).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	q(&org, `INSERT INTO orgs (name) VALUES ('Acme') RETURNING id`)
	q(&site, `INSERT INTO sites (org_id, name, domain) VALUES ($1, 'Shop', 'shop.example') RETURNING id`, org)
	q(&gone, `INSERT INTO sites (org_id, name, domain) VALUES ($1, 'Gone', 'gone.example') RETURNING id`, org)
	q(&approved, `INSERT INTO service_accounts (org_id, name, description, kind, role) VALUES ($1, 'Server-side tracking',
		'Ingest tokens approved for AI clients (MCP request_ingest_token); each token is limited to ingest:write on one site.',
		'integration', 'admin') RETURNING id`, org)
	var other int
	q(&other, `INSERT INTO orgs (name) VALUES ('Other') RETURNING id`)
	q(&person, `INSERT INTO service_accounts (org_id, name, kind, role) VALUES ($1, 'Server-side tracking', 'integration', 'viewer') RETURNING id`, other)
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO api_tokens (org_id, name, token_hash, kind, service_account_id, scopes_v2, site_ids)
		VALUES ($1, 'a', 'h1', 'service', $2, '{ingest:write}', ARRAY[$3::int, $4::int])`, org, approved, site, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM sites WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	var marked string
	q(&marked, `SELECT coalesce(string_agg(id::text, ',' ORDER BY id), '') FROM service_accounts WHERE ingest_tokens`)
	var grants int
	q(&grants, `SELECT count(*) FROM site_grants WHERE service_account_id = $1 AND site_id = $2 AND role = 'site_admin'`, approved, site)
	if marked != strconv.FormatInt(approved, 10) || grants != 1 {
		t.Errorf("marked %v (want %d), site admin grants %d", marked, approved, grants)
	}
}
