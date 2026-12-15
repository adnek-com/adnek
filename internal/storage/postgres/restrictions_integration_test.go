//go:build integration

package postgres

import (
	"database/sql"
	"io/fs"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/oauth"
)

// TestIntegrationMCPRestrictions: the org's mcp_deny_classes (00107) and the restrictions of tokens, codes and OAuth
// grants (00108) round-trip; the code's choice reaches the grant, and both can be changed later.
func TestIntegrationMCPRestrictions(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateUser(ctx, iam.User{Email: "ana@example.com", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddMembership(ctx, org.ID, u.ID, authz.Membership{Role: authz.RoleAdmin}, 0); err != nil {
		t.Fatal(err)
	}

	pol, err := db.OrgPolicy(ctx, org.ID)
	if err != nil || len(pol.MCPDenyClasses) != 0 {
		t.Fatalf("new org denies %v, %v", pol.MCPDenyClasses, err)
	}
	pol.MCPDenyClasses = []string{"commerce", "error_text"}
	if err := db.UpdateOrgPolicy(ctx, org.ID, pol, 0); err != nil {
		t.Fatal(err)
	}
	_, pols, err := db.UserGrants(ctx, u.ID) // the policies every token of the user is checked against
	if err != nil || !slices.Equal(pols[org.ID].MCPDenyClasses, pol.MCPDenyClasses) {
		t.Fatalf("user policies deny %v, %v", pols[org.ID].MCPDenyClasses, err)
	}
	pol.MCPDenyClasses = []string{"aggregate"}
	if err := db.UpdateOrgPolicy(ctx, org.ID, pol, 0); err == nil {
		t.Error("the database accepted an unknown class")
	}

	r := authz.Restrictions{Toolsets: []string{"reporting"}, DenyClasses: []string{"visitor"}, WriteMode: authz.WritePropose,
		MaxRangeDays: 31, Limits: authz.Limits{PerMin: 5, PerDay: 100, WritesPerHour: 2}}
	tok, err := db.CreateToken(ctx, iam.Token{OrgID: org.ID, Name: "t", Kind: iam.TokenKindPersonal, UserID: u.ID, Hash: "feed",
		Last4: "feed", Scopes: []authz.Permission{authz.StatsRead}, Restrictions: r})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.TokenByHash(ctx, "feed"); err != nil || !reflect.DeepEqual(got.Restrictions, r) {
		t.Fatalf("token restrictions = %+v, %v", got.Restrictions, err)
	}
	if err := db.SetTokenRestrictions(ctx, org.ID, tok.ID, authz.Restrictions{}); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListTokens(ctx, iam.TokenFilter{OrgID: org.ID}); err != nil || len(list) != 1 ||
		!reflect.DeepEqual(list[0].Restrictions, authz.Restrictions{}) {
		t.Fatalf("listed token = %+v, %v", list, err)
	}

	now := time.Now()
	if err := db.CreateOAuthClient(ctx, oauth.Client{ID: "dcr_1", Registration: oauth.RegDCR, Name: "CLI",
		RedirectURIs: []string{"http://127.0.0.1/cb"}}); err != nil {
		t.Fatal(err)
	}
	chosen := authz.Restrictions{Toolsets: []string{"insights", "reporting"}}
	code := oauth.Code{Hash: []byte("code-1"), ClientID: "dcr_1", UserID: u.ID, OrgID: org.ID, RedirectURI: "http://127.0.0.1/cb",
		CodeChallenge: "c", Resource: "https://a.example/mcp", Scopes: []authz.Permission{authz.StatsRead},
		RefreshDays: 30, ExpiresAt: now.Add(time.Minute), Restrictions: chosen}
	if err := db.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	c, err := db.OAuthCode(ctx, code.Hash)
	if err != nil || !reflect.DeepEqual(c.Restrictions, chosen) {
		t.Fatalf("code restrictions = %+v, %v", c.Restrictions, err)
	}
	g, err := db.RedeemOAuthCode(ctx, code.Hash, oauth.Grant{OrgID: org.ID, UserID: u.ID, ClientID: "dcr_1", Resource: code.Resource,
		Scopes: code.Scopes, RefreshDays: 30, ExpiresAt: now.Add(oauth.MaxGrantAge), Restrictions: c.Restrictions},
		oauth.Token{Hash: []byte("at"), Kind: oauth.KindAccess, ExpiresAt: now.Add(time.Hour)},
		oauth.Token{Hash: []byte("rt"), Kind: oauth.KindRefresh, ExpiresAt: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, got, err := db.OAuthToken(ctx, []byte("at")); err != nil || !reflect.DeepEqual(got.Restrictions, chosen) {
		t.Fatalf("grant restrictions = %+v, %v", got.Restrictions, err)
	}
	narrower := authz.Restrictions{Toolsets: []string{"insights"}, WriteMode: authz.WriteRead}
	if err := db.SetUserOAuthGrantRestrictions(ctx, u.ID+1, g.ID, narrower); err == nil {
		t.Error("another user changed the grant")
	}
	if err := db.SetUserOAuthGrantRestrictions(ctx, u.ID, g.ID, narrower); err != nil {
		t.Fatal(err)
	}
	if list, err := db.ListUserOAuthGrants(ctx, u.ID); err != nil || len(list) != 1 || !reflect.DeepEqual(list[0].Restrictions, narrower) {
		t.Fatalf("listed grants = %+v, %v", list, err)
	}
}

// TestAgentTokensProposeMigration applies 00115: agent tokens without a write mode (stored before 00108) propose; an
// explicit write mode and other service accounts' tokens stay as they are.
func TestAgentTokensProposeMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 114); err != nil {
		t.Fatal(err)
	}
	var org uint32
	if err := sqlDB.QueryRowContext(ctx, `INSERT INTO orgs (name) VALUES ('Acme') RETURNING id`).Scan(&org); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		kind, stored, want string
		id                 int64
	}{
		{kind: "agent", stored: `{}`, want: authz.WritePropose},
		{kind: "agent", stored: `{"write_mode": "direct", "max_range_days": 30}`, want: authz.WriteDirect},
		{kind: "ci", stored: `{}`, want: ""},
	}
	for i := range cases {
		c := &cases[i]
		if err := sqlDB.QueryRowContext(ctx, `WITH sa AS (
				INSERT INTO service_accounts (org_id, name, kind, role) VALUES ($1, $2, $3, 'viewer') RETURNING id)
			INSERT INTO api_tokens (org_id, name, token_hash, service_account_id, restrictions)
			SELECT $1, $2, $2, id, $4::jsonb FROM sa RETURNING id`, org, "t"+strconv.Itoa(i), c.kind, c.stored).Scan(&c.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var mode string
		if err := sqlDB.QueryRowContext(ctx, `SELECT COALESCE(restrictions ->> 'write_mode', '') FROM api_tokens WHERE id = $1`, c.id).Scan(&mode); err != nil || mode != c.want {
			t.Errorf("%s token, stored %s: write mode = %q (%v), want %q", c.kind, c.stored, mode, err, c.want)
		}
	}
}
