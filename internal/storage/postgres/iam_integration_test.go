//go:build integration

package postgres

import (
	"database/sql"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// TestIAMMigration applies 00005_iam on top of a database the previous release wrote to (orgs, sites,
// scaffold tokens), runs step M2 and checks that every legacy token keeps working with exactly its mapped scopes.
func TestIAMMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 4); err != nil {
		t.Fatal(err)
	}

	// Data written by the previous release.
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	org, err := db.CreateOrg(ctx, "Legacy")
	if err != nil {
		t.Fatal(err)
	}
	// The previous release's columns only (CreateSite now also reads visitor_log_enabled from 00005).
	var site struct{ ID uint32 }
	if err := db.Pool.QueryRow(ctx, `INSERT INTO sites (org_id, name, domain) VALUES ($1, 'Shop', 'shop.example.com') RETURNING id`,
		int32(org.ID)).Scan(&site.ID); err != nil {
		t.Fatal(err)
	}
	legacy := map[string][]string{"ingest": {"ingest"}, "reader": {"read:stats"}, "bootstrap admin": {"admin"}, "empty": nil}
	plain := map[string]string{}
	for name, scopes := range legacy {
		if plain[name], _, err = db.CreateAPIToken(ctx, org.ID, name, scopes); err != nil {
			t.Fatal(err)
		}
	}

	// M1: expand. Old queries keep working.
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	if tok, err := db.LookupAPIToken(ctx, plain["reader"]); err != nil || !slices.Equal(tok.Scopes, []string{"read:stats"}) {
		t.Fatalf("old lookup after M1 = %+v, %v", tok, err)
	}
	if _, err := db.OrgPolicy(ctx, org.ID); err != nil {
		t.Errorf("policy row for existing org: %v", err)
	}
	newOrg, _ := db.CreateOrg(ctx, "New")
	if pol, err := db.OrgPolicy(ctx, newOrg.ID); err != nil || pol.TokenMaxDays != 365 || pol.SessionIdleMinutes != 1440 || !pol.MCPEnabled {
		t.Errorf("policy row for new org = %+v, %v", pol, err)
	}
	var vlog bool
	if err := db.Pool.QueryRow(ctx, `SELECT visitor_log_enabled FROM sites WHERE id = $1`, site.ID).Scan(&vlog); err != nil || !vlog {
		t.Errorf("visitor_log_enabled = %v, %v", vlog, err)
	}

	svc, err := iam.New(db, iam.Config{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]authz.Permission{
		"ingest": {authz.IngestWrite}, "reader": {authz.StatsRead},
		"bootstrap admin": authz.RoleAdmin.Permissions(true), "empty": {},
	}
	check := func(stage string) {
		t.Helper()
		res := authz.Site(org.ID, site.ID, true)
		for name, tok := range plain {
			p, err := svc.VerifyToken(ctx, tok)
			if err != nil || p.Kind != authz.KindServiceAccount || p.Cred.Type != authz.CredLegacyToken || p.OrgID != org.ID {
				t.Fatalf("%s %s: %+v, %v", stage, name, p, err)
			}
			if !slices.Equal(p.Cred.Scopes, want[name]) {
				t.Errorf("%s %s scopes = %v, want %v", stage, name, p.Cred.Scopes, want[name])
			}
			if got := authz.Decide(p, authz.IngestWrite, res).Allowed(); got != (name != "reader" && name != "empty") {
				t.Errorf("%s %s ingest:write = %v", stage, name, got)
			}
			if got := authz.Decide(p, authz.StatsRead, res).Allowed(); got != (name == "reader" || name == "bootstrap admin") {
				t.Errorf("%s %s stats:read = %v", stage, name, got)
			}
		}
	}
	check("before M2")

	// M2: legacy service accounts, then the owner constraint. Idempotent.
	n, err := svc.MigrateLegacyTokens(ctx)
	if err != nil || n != len(legacy) {
		t.Fatalf("M2 = %d, %v", n, err)
	}
	check("after M2")
	if n, err := svc.MigrateLegacyTokens(ctx); err != nil || n != 0 {
		t.Errorf("M2 again = %d, %v", n, err)
	}
	var names []string
	rows, _ := db.Pool.Query(ctx, `SELECT name FROM service_accounts WHERE org_id = $1 AND kind = 'legacy' AND role = 'admin' ORDER BY id`, org.ID)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		names = append(names, s)
	}
	if len(names) != len(legacy) || !slices.ContainsFunc(names, func(s string) bool { return len(s) > 8 && s[:8] == "legacy: " }) {
		t.Errorf("legacy service accounts = %v", names)
	}
	if _, _, err := db.CreateAPIToken(ctx, org.ID, "ownerless", []string{"read:stats"}); err == nil {
		t.Error("api_tokens_owner_chk missing: ownerless token inserted")
	}

	// Down and up again.
	if _, err := p.DownTo(ctx, 4); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func TestAuditPartitions(t *testing.T) {
	ctx, _, db := setup(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = db.EnsureAuditPartitions(ctx) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var parts []string
	rows, err := db.Pool.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'audit_events'::regclass ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		parts = append(parts, s)
	}
	now := time.Now().UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var want []string
	for i := range 3 {
		want = append(want, "audit_events_"+first.AddDate(0, i, 0).Format("200601"))
	}
	if !slices.Equal(parts, want) {
		t.Errorf("partitions = %v, want %v", parts, want)
	}
	if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (actor_type, action, outcome) VALUES ('cli', 'test.event', 'success')`); err != nil {
		t.Errorf("insert into current partition: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (occurred_at, actor_type, action, outcome)
		VALUES (date_trunc('month', now()) + interval '2 months 1 day', 'cli', 'test.event', 'success')`); err != nil {
		t.Errorf("insert two months ahead: %v", err)
	}
}
