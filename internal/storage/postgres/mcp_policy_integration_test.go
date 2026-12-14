//go:build integration

package postgres

import (
	"database/sql"
	"io/fs"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
)

// TestIntegrationMCPScopeCeiling: new orgs get MCP with the ceiling [stats:read], and the ceiling round-trips.
func TestIntegrationMCPScopeCeiling(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	pol, err := db.OrgPolicy(ctx, org.ID)
	if err != nil || !pol.MCPEnabled || !slices.Equal(pol.MCPScopeCeiling, []authz.Permission{authz.StatsRead}) {
		t.Fatalf("new org policy = %+v, %v", pol, err)
	}
	pol.MCPScopeCeiling = []authz.Permission{authz.StatsRead, authz.VisitsRead, authz.ConfigWrite}
	if err := db.UpdateOrgPolicy(ctx, org.ID, pol, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := db.OrgPolicy(ctx, org.ID); err != nil || !slices.Equal(got.MCPScopeCeiling, pol.MCPScopeCeiling) {
		t.Fatalf("after update = %+v, %v", got, err)
	}
}

// TestMCPScopeCeilingMigration applies 00103 to orgs of the previous release: MCP writes off → [stats:read], on →
// [stats:read, config:write]; then mcp_write_enabled, which old pods still read and write, stays in step with the
// ceiling both ways.
func TestMCPScopeCeilingMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 102); err != nil {
		t.Fatal(err)
	}
	var readOnly, writes uint32
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ('Read') RETURNING id`).Scan(&readOnly); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ('Write') RETURNING id`).Scan(&writes); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE org_policies SET mcp_write_enabled = true WHERE org_id = $1`, writes); err != nil {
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
	ceiling := func(org uint32) []authz.Permission {
		t.Helper()
		pol, err := db.OrgPolicy(ctx, org)
		if err != nil {
			t.Fatal(err)
		}
		return pol.MCPScopeCeiling
	}
	if got := ceiling(readOnly); !slices.Equal(got, []authz.Permission{authz.StatsRead}) {
		t.Errorf("writes off: %v", got)
	}
	if got := ceiling(writes); !slices.Equal(got, []authz.Permission{authz.StatsRead, authz.ConfigWrite}) {
		t.Errorf("writes on: %v", got)
	}

	writeFlag := func(org uint32) bool {
		t.Helper()
		var on bool
		if err := sqlDB.QueryRowContext(ctx, `SELECT mcp_write_enabled FROM org_policies WHERE org_id = $1`, org).Scan(&on); err != nil {
			t.Fatal(err)
		}
		return on
	}
	// A new pod writes the ceiling: the old flag follows.
	pol, err := db.OrgPolicy(ctx, readOnly)
	if err != nil {
		t.Fatal(err)
	}
	pol.MCPScopeCeiling = []authz.Permission{authz.StatsRead, authz.AnnotationsWrite}
	if err := db.UpdateOrgPolicy(ctx, readOnly, pol, 0); err != nil {
		t.Fatal(err)
	}
	if !writeFlag(readOnly) {
		t.Error("ceiling with annotations:write: old flag still off")
	}
	pol.MCPScopeCeiling = []authz.Permission{authz.VisitsRead}
	if err := db.UpdateOrgPolicy(ctx, readOnly, pol, 0); err != nil {
		t.Fatal(err)
	}
	if writeFlag(readOnly) {
		t.Error("read-only ceiling: old flag still on")
	}
	// An old pod writes the flag: the ceiling follows.
	if _, err := sqlDB.ExecContext(ctx, `UPDATE org_policies SET mcp_write_enabled = false WHERE org_id = $1`, writes); err != nil {
		t.Fatal(err)
	}
	if got := ceiling(writes); !slices.Equal(got, []authz.Permission{authz.StatsRead}) {
		t.Errorf("old pod turned writes off: %v", got)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE org_policies SET mcp_write_enabled = true WHERE org_id = $1`, writes); err != nil {
		t.Fatal(err)
	}
	if got := ceiling(writes); !slices.Equal(got, []authz.Permission{authz.StatsRead, authz.ConfigWrite}) {
		t.Errorf("old pod turned writes on: %v", got)
	}
}

// TestMCPCeilingAreasMigration applies 00114: a ceiling with permissions outside the UI's areas (authz.MCPCeilingAreas),
// which the API accepted before, keeps only the area permissions.
func TestMCPCeilingAreasMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 113); err != nil {
		t.Fatal(err)
	}
	var wide, areas uint32
	for name, id := range map[string]*uint32{"Wide": &wide, "Areas": &areas} {
		if err := sqlDB.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ($1) RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE org_policies SET mcp_scope_ceiling = CASE org_id
		WHEN $1 THEN '{stats:read,goals:write,shares:manage,visits:read}'::text[] ELSE '{stats:read,config:write,audit:read}'::text[] END
		WHERE org_id IN ($1, $2)`, wide, areas); err != nil {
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
	for org, want := range map[uint32][]authz.Permission{
		wide:  {authz.StatsRead, authz.VisitsRead},
		areas: {authz.StatsRead, authz.ConfigWrite, authz.AuditRead},
	} {
		if pol, err := db.OrgPolicy(ctx, org); err != nil || !slices.Equal(pol.MCPScopeCeiling, want) {
			t.Errorf("org %d: ceiling = %v (%v), want %v", org, pol.MCPScopeCeiling, err, want)
		}
	}
}
