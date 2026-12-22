//go:build integration

package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// SEC-06: deleting a site queues it (trigger, same transaction); the queue records failures and forgets purged
// sites; the orphan sweep queues only ids Postgres handed out and no longer has.
func TestIntegrationSiteDeletionQueue(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	s, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := db.CreateSite(ctx, org.ID, "Blog", "blog.example", "", "")
	if err := db.DeleteSite(ctx, org.ID, s.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := db.PendingSiteDeletions(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != s.ID || pending[0].OrgID != org.ID {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	if err := db.FinishSiteDeletion(ctx, pending[0], "clickhouse down"); err != nil {
		t.Fatal(err)
	}
	var attempts int
	var last string
	if err := db.Pool.QueryRow(ctx, "SELECT attempts, last_error FROM pending_site_deletions WHERE site_id = $1", int32(s.ID)).
		Scan(&attempts, &last); err != nil || attempts != 1 || last != "clickhouse down" {
		t.Fatalf("failed attempt = %d %q %v", attempts, last, err)
	}
	// A long error cut at 500 bytes must not split a character: Postgres rejects invalid UTF-8 (ARCH-6).
	if err := db.FinishSiteDeletion(ctx, pending[0], strings.Repeat("a", 499)+"é and more"); err != nil {
		t.Fatalf("long failure: %v", err)
	}
	if err := db.FinishSiteDeletion(ctx, pending[0], ""); err != nil {
		t.Fatal(err)
	}
	if pending, _ = db.PendingSiteDeletions(ctx); len(pending) != 0 {
		t.Fatalf("purged site still queued: %+v", pending)
	}

	// Orphans: the deleted site's rows are queued again; an existing site and an id Postgres never handed out are not.
	n, err := db.QueueOrphanSites(ctx, []sites.Site{{OrgID: org.ID, ID: s.ID}, {OrgID: org.ID, ID: keep.ID}, {OrgID: 9, ID: 999999}})
	if err != nil || n != 1 {
		t.Fatalf("orphans queued = %d, %v", n, err)
	}
	if pending, _ = db.PendingSiteDeletions(ctx); len(pending) != 1 || pending[0].ID != s.ID {
		t.Fatalf("pending after sweep = %+v", pending)
	}
}

// SEC-11: `adnek secrets rotate` re-seals values under the old key and leaves current ones alone.
func TestIntegrationResealSecrets(t *testing.T) {
	ctx, _, db := setup(t)
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	old, _ := iam.NewSealer(oldKey)
	var uid int64
	if err := db.Pool.QueryRow(ctx, "INSERT INTO users (email) VALUES ('a@x.example') RETURNING id").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	binding := iam.SealedIn("users.totp_secret_enc", uid) // INJ-6: values are bound to their row
	enc, _ := old.Seal([]byte("JBSWY3DPEHPK3PXP"), binding)
	if _, err := db.Pool.Exec(ctx, "UPDATE users SET totp_secret_enc = $1 WHERE id = $2", enc, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (email) VALUES ('b@x.example')"); err != nil {
		t.Fatal(err)
	}
	rotated, _ := iam.NewSealer(newKey, oldKey)
	reseal := func(v []byte, b string) ([]byte, bool, error) {
		if rotated.Current(v) {
			return nil, false, nil
		}
		pt, err := rotated.Open(v, b)
		if err != nil {
			return nil, false, err
		}
		out, err := rotated.Seal(pt, b)
		return out, true, err
	}
	if n, err := db.ResealSecrets(ctx, reseal); err != nil || n != 1 {
		t.Fatalf("reseal = %d, %v", n, err)
	}
	if n, err := db.ResealSecrets(ctx, reseal); err != nil || n != 0 {
		t.Fatalf("second reseal = %d, %v", n, err)
	}
	var got []byte
	if err := db.Pool.QueryRow(ctx, "SELECT totp_secret_enc FROM users WHERE email = 'a@x.example'").Scan(&got); err != nil {
		t.Fatal(err)
	}
	newOnly, _ := iam.NewSealer(newKey)
	if pt, err := newOnly.Open(got, binding); err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("after rotation = %q, %v", pt, err)
	}
}

// SEC-05: row-level security, fail-closed (migrations 00042, 00044). A tenant-scoped context sees and writes only its
// org's rows even through a query without an org filter; a context without a tenant sees no tenant row at all, on
// every protected table; system work (authz.System) sees every org; the pre-org lookups find their key in any org
// from an unscoped context; pooled connections switch scope per use.
func TestIntegrationRowLevelSecurity(t *testing.T) {
	sys, _, db := setup(t)
	none := t.Context() // a request before it knows its org
	a, _ := db.CreateOrg(sys, "A")
	b, _ := db.CreateOrg(sys, "B")
	sa, err := db.CreateSite(sys, a.ID, "A site", "a.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := db.CreateSite(sys, b.ID, "B site", "b.example", "", "")
	u, err := db.CreateUser(sys, iam.User{Email: "u@b.example", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddMembership(sys, b.ID, u.ID, authz.Membership{Role: authz.RoleAdmin}, 0); err != nil {
		t.Fatal(err)
	}
	tok, err := db.CreateToken(sys, iam.Token{OrgID: b.ID, Name: "t", Kind: iam.TokenKindPersonal, UserID: u.ID, Hash: "feed", Scopes: []authz.Permission{}})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := db.CreateInvitation(sys, iam.Invitation{OrgID: b.ID, Email: "new@b.example", Role: authz.RoleViewer, Delivery: "link",
		TokenHash: []byte("invite"), ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, `INSERT INTO goals (org_id, site_id, name, match_type, match_value) VALUES ($1, $2, 'g', 'path_equals', '/g')`,
		int32(a.ID), int32(sa.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, "INSERT INTO audit_events (org_id, actor_type, action, outcome) VALUES ($1, 'system', 'x.test', 'success')", int32(a.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, "INSERT INTO org_domains (org_id, domain, verification_token) VALUES ($1, 'b.example', 'x')", int32(b.ID)); err != nil {
		t.Fatal(err)
	}
	// The tables of migration 00046: an OAuth grant with a token, a queued site deletion, session activity in org B.
	var grantID int64
	if err := db.Pool.QueryRow(sys, `WITH c AS (INSERT INTO oauth_clients (client_id, registration, name, redirect_uris)
			VALUES ('cli', 'dcr', 'Client', '{https://c.example/cb}') RETURNING client_id)
		INSERT INTO oauth_grants (org_id, user_id, client_id, resource, scopes, refresh_days, expires_at)
		SELECT $1, $2, client_id, 'https://a.example/mcp', '{}', 30, now() + interval '1 day' FROM c RETURNING id`,
		int32(b.ID), u.ID).Scan(&grantID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, "INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at) VALUES ('oauth', $1, 'access', now() + interval '1 hour')", grantID); err != nil {
		t.Fatal(err)
	}
	// Migration 00047: an authorization code in each of orgs A and B.
	if _, err := db.Pool.Exec(sys, `INSERT INTO oauth_codes (code_hash, client_id, user_id, org_id, redirect_uri, code_challenge,
			resource, scopes, refresh_days, expires_at)
		VALUES ('code-a', 'cli', $1, $2, 'https://c.example/cb', 'x', 'https://a.example/mcp', '{}', 30, now() + interval '1 minute'),
		       ('code-b', 'cli', $1, $3, 'https://c.example/cb', 'x', 'https://a.example/mcp', '{}', 30, now() + interval '1 minute')`,
		u.ID, int32(a.ID), int32(b.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, "INSERT INTO pending_site_deletions (org_id, site_id) VALUES ($1, 999999)", int32(a.ID)); err != nil {
		t.Fatal(err)
	}
	sess, err := db.CreateSession(sys, iam.Session{TokenHash: []byte("sess"), UserID: u.ID, AuthMethod: "password", AAL: 1,
		AuthTime: time.Now(), ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.TouchSessionOrg(authz.WithTenant(none, b.ID), sess.ID, b.ID); err != nil { // a request scoped to org B
		t.Fatal(err)
	}
	count := func(ctx context.Context, q string, args ...any) (n int) {
		t.Helper()
		if err := db.Pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Every protected table: empty without a tenant, through the pool and on a raw connection as adnek_app.
	rows, err := db.Pool.Query(sys, "SELECT tablename FROM pg_policies WHERE policyname = 'tenant' ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(tables) < 30 {
		t.Fatalf("protected tables = %v, %v", tables, err)
	}
	for _, tbl := range []string{"oauth_grants", "oauth_codes", "pending_site_deletions", "session_org_activity"} {
		if !slices.Contains(tables, tbl) {
			t.Errorf("%s has no tenant policy", tbl)
		}
	}
	raw, err := db.Pool.Acquire(sys)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Release()
	seeded := 0
	for _, tbl := range tables {
		q := "SELECT count(*) FROM " + pgx.Identifier{tbl}.Sanitize()
		if count(sys, q) > 0 {
			seeded++
		}
		if n := count(none, q); n != 0 {
			t.Errorf("%s: a context without a tenant sees %d rows, want 0", tbl, n)
		}
		var n int
		err := pgx.BeginFunc(sys, raw.Conn(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(sys, "SELECT set_config('adnek.org_id', '', true), set_config('role', 'adnek_app', true)"); err != nil {
				return err
			}
			return tx.QueryRow(sys, q).Scan(&n)
		})
		if err != nil || n != 0 {
			t.Errorf("%s: an unscoped connection as adnek_app sees %d rows (%v), want 0", tbl, n, err)
		}
	}
	if seeded < 8 {
		t.Errorf("only %d protected tables have rows: the empty-without-tenant check proves little", seeded)
	}

	scopedA := authz.WithTenant(none, a.ID)
	for i := range 3 { // several acquisitions: the scope follows the context, not the connection
		if n := count(scopedA, "SELECT count(*) FROM sites WHERE NOT all_sites"); n != 1 {
			t.Fatalf("round %d: org A scope sees %d sites, want 1", i, n)
		}
		if n := count(none, "SELECT count(*) FROM sites"); n != 0 {
			t.Fatalf("round %d: no tenant sees %d sites, want 0", i, n)
		}
		if n := count(sys, "SELECT count(*) FROM sites WHERE NOT all_sites"); n != 2 {
			t.Fatalf("round %d: system sees %d sites, want 2", i, n)
		}
	}
	if n := count(scopedA, "SELECT count(*) FROM sites WHERE id = $1", int32(sb.ID)); n != 0 {
		t.Error("org A scope reads org B's site by id")
	}
	// An org-bound principal scopes by itself; a request scopes once authorized.
	if n := count(authz.WithPrincipal(none, authz.Principal{Kind: authz.KindUser, OrgID: b.ID}), "SELECT count(*) FROM sites WHERE NOT all_sites"); n != 1 {
		t.Errorf("org-bound principal sees %d sites, want 1", n)
	}
	req := authz.WithRequestTenant(none)
	if n := count(req, "SELECT count(*) FROM sites"); n != 0 {
		t.Errorf("request before its authorization sees %d sites, want 0", n)
	}
	authz.Scope(req, b.ID)
	if n := count(req, "SELECT count(*) FROM sites WHERE id = $1", int32(sb.ID)); n != 1 {
		t.Errorf("request scoped to org B sees %d of its sites, want 1", n)
	}

	// Writes into another tenant fail; without a tenant they fail too; updates of other orgs' rows touch nothing.
	insGoal := "INSERT INTO goals (org_id, site_id, name, match_type, match_value) VALUES ($1, $2, 'x', 'path_equals', '/x')"
	for name, ctx := range map[string]context.Context{"org A scope": scopedA, "no tenant": none} {
		if _, err := db.Pool.Exec(ctx, insGoal, int32(b.ID), int32(sb.ID)); err == nil || !strings.Contains(err.Error(), "row-level security") {
			t.Errorf("%s inserting a goal into org B: %v", name, err)
		}
	}
	if _, err := db.Pool.Exec(sys, insGoal, int32(b.ID), int32(sb.ID)); err != nil {
		t.Errorf("system insert: %v", err)
	}
	if tag, err := db.Pool.Exec(scopedA, "UPDATE sites SET name = 'pwned' WHERE id = $1", int32(sb.ID)); err != nil || tag.RowsAffected() != 0 {
		t.Errorf("org A scope updated org B's site: %v %v", tag, err)
	}
	// Audit rows: scoped reads, inserts always allowed.
	if _, err := db.Pool.Exec(none, "INSERT INTO audit_events (org_id, actor_type, action, outcome) VALUES (NULL, 'system', 'instance.test', 'success')"); err != nil {
		t.Errorf("audit insert without a tenant: %v", err)
	}
	// IAM-7: request work cannot change or delete audit rows, not even its own org's; system work (IP truncation) can.
	for _, q := range []string{"UPDATE audit_events SET action = 'x.forged' WHERE org_id = $1", "DELETE FROM audit_events WHERE org_id = $1"} {
		if _, err := db.Pool.Exec(scopedA, q, int32(a.ID)); err == nil {
			t.Errorf("request work ran %q on the audit log", q)
		}
	}
	if _, err := db.Pool.Exec(sys, "UPDATE audit_events SET ip = NULL WHERE org_id = $1", int32(a.ID)); err != nil {
		t.Errorf("system update of the audit log: %v", err)
	}

	// Pre-org lookups (SECURITY DEFINER functions): from a context without a tenant they find their key in any org,
	// and nothing else.
	if list, err := db.SitesByIDs(none, []uint32{sa.ID, sb.ID}); err != nil || len(list) != 2 {
		t.Errorf("SitesByIDs without a tenant = %+v, %v", list, err)
	}
	if list, err := db.SitesByIDs(none, []uint32{sb.ID}); err != nil || len(list) != 1 || list[0].OrgID != b.ID {
		t.Errorf("SitesByIDs(org B site) = %+v, %v", list, err)
	}
	if got, err := db.TokenByHash(none, "feed"); err != nil || got.ID != tok.ID || got.OrgID != b.ID || !got.OwnerActive {
		t.Errorf("TokenByHash without a tenant = %+v, %v", got, err)
	}
	if _, err := db.TokenByHash(none, "unknown"); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("TokenByHash(unknown) = %v, want ErrNotFound", err)
	}
	if got, err := db.InvitationByHash(none, []byte("invite")); err != nil || got.ID != inv.ID {
		t.Errorf("InvitationByHash without a tenant = %+v, %v", got, err)
	}
	if g, pols, err := db.UserGrants(none, u.ID); err != nil || len(g.Orgs) != 1 || g.Orgs[b.ID].Role != authz.RoleAdmin || len(pols) != 1 {
		t.Errorf("UserGrants without a tenant = %+v %+v, %v", g, pols, err)
	}
	if tk, g, err := db.OAuthToken(none, []byte("oauth")); err != nil || tk.GrantID != grantID || g.OrgID != b.ID {
		t.Errorf("OAuthToken without a tenant = %+v %+v, %v", tk, g, err)
	}
	if _, _, err := db.OAuthToken(none, []byte("unknown")); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("OAuthToken(unknown) = %v, want ErrNotFound", err)
	}
	for hash, want := range map[string]uint32{"code-a": a.ID, "code-b": b.ID} {
		if c, err := db.OAuthCode(none, []byte(hash)); err != nil || c.OrgID != want {
			t.Errorf("OAuthCode(%s) without a tenant = %+v, %v, want org %d", hash, c, err, want)
		}
		var org *int32
		if err := db.Pool.QueryRow(authz.WithTenant(none, a.ID), "SELECT adnek_oauth_code_org($1)", []byte(hash)).Scan(&org); err != nil || org == nil || uint32(*org) != want {
			t.Errorf("adnek_oauth_code_org(%s) from org A = %v, %v, want %d", hash, org, err, want)
		}
	}
	if _, err := db.OAuthCode(none, []byte("unknown")); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("OAuthCode(unknown) = %v, want ErrNotFound", err)
	}
	if n := count(authz.WithTenant(none, a.ID), "SELECT count(*) FROM oauth_codes"); n != 1 {
		t.Errorf("org A scope sees %d codes, want 1 (its own)", n)
	}
	if list, err := db.ListUserOAuthGrants(none, u.ID); err != nil || len(list) != 1 || list[0].ID != grantID {
		t.Errorf("ListUserOAuthGrants without a tenant (/me) = %+v, %v", list, err)
	}
	if act, err := db.SessionOrgActivity(none, sess.ID); err != nil || len(act) != 1 || act[b.ID].IsZero() {
		t.Errorf("SessionOrgActivity without a tenant = %v, %v", act, err)
	}
	if err := db.TouchSessionOrg(none, sess.ID, a.ID); err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Errorf("TouchSessionOrg without a tenant = %v, want a row-level security error", err)
	}
	// The deleted-site queue trigger writes whatever the caller's scope: an org deleted from an unscoped context takes
	// its sites along (foreign key cascade) and still queues them.
	c, _ := db.CreateOrg(sys, "C")
	sc, err := db.CreateSite(sys, c.ID, "C site", "c.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(none, "DELETE FROM orgs WHERE id = $1", int32(c.ID)); err != nil {
		t.Fatalf("delete org without a tenant: %v", err)
	}
	if list, err := db.PendingSiteDeletions(sys); err != nil || len(list) != 2 || !slices.ContainsFunc(list, func(s sites.Site) bool { return s.ID == sc.ID && s.OrgID == c.ID }) {
		t.Errorf("PendingSiteDeletions (system) = %+v, %v, want the seeded site and org C's", list, err)
	}
	if list, err := db.PendingSiteDeletions(none); err != nil || len(list) != 0 {
		t.Errorf("PendingSiteDeletions without a tenant = %+v, %v, want none", list, err)
	}
	for kind, want := range map[string]uint32{"site": a.ID, "dashboard": 0, "nope": 0} {
		if got, err := db.ResourceOrg(none, kind, int64(sa.ID)); err != nil || got != want {
			t.Errorf("ResourceOrg(%s) = %d, %v, want %d", kind, got, err, want)
		}
	}
	var owner string
	if err := db.Pool.QueryRow(sys, "SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE proname = 'adnek_sites_by_ids'").Scan(&owner); err != nil || owner != "adnek_system" {
		t.Errorf("adnek_sites_by_ids owner = %q, %v, want adnek_system", owner, err)
	}
	if warn, err := db.RowSecurityWarning(none); err != nil || warn != "" {
		t.Errorf("RowSecurityWarning = %q, %v", warn, err)
	}
}

// managedPostgres starts Postgres 17 with a database owned by the login role app (attrs: its role attributes, e.g.
// NOCREATEROLE as on CloudNativePG); it returns app's URL and a superuser connection (the operator or a DBA).
func managedPostgres(t *testing.T, attrs string) (string, *pgx.Conn) {
	t.Helper()
	ctx := t.Context()
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	superURL, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	su, err := pgx.Connect(ctx, superURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = su.Close(context.WithoutCancel(ctx)) })
	for _, q := range []string{"CREATE ROLE app LOGIN PASSWORD 'app' NOSUPERUSER NOBYPASSRLS " + attrs, "CREATE DATABASE appdb OWNER app"} {
		if _, err := su.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	return strings.Replace(strings.Replace(superURL, "adnek:adnek@", "app:app@", 1), "/adnek?", "/appdb?", 1), su
}

// assertRowSecurity checks tenant isolation on db: nothing without a tenant, one org's rows for it, all for system work.
func assertRowSecurity(t *testing.T, db *DB) {
	t.Helper()
	ctx := t.Context()
	sys := authz.System(ctx)
	a, _ := db.CreateOrg(sys, "A")
	b, _ := db.CreateOrg(sys, "B")
	sa, err := db.CreateSite(sys, a.ID, "A site", "a.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSite(sys, b.ID, "B site", "b.example", "", ""); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		ctx  context.Context
		want int
	}{"no tenant": {ctx, 0}, "org A": {authz.WithTenant(ctx, a.ID), 1}, "system": {sys, 2}} {
		var n int
		if err := db.Pool.QueryRow(c.ctx, "SELECT count(*) FROM sites WHERE NOT all_sites").Scan(&n); err != nil || n != c.want {
			t.Errorf("%s sees %d sites (%v), want %d", name, n, err, c.want)
		}
	}
	if list, err := db.SitesByIDs(ctx, []uint32{sa.ID}); err != nil || len(list) != 1 {
		t.Errorf("SitesByIDs without a tenant = %+v, %v", list, err)
	}
}

// SEC-05: managed Postgres, where the app user may not create roles and is not a superuser. The migrations still
// run, the policies bind the app user itself (fail-closed without a tenant), system work and the pre-org functions
// still see every org, and the startup warning says so.
func TestIntegrationRowLevelSecurityWithoutCreateRole(t *testing.T) {
	url, _ := managedPostgres(t, "NOCREATEROLE")
	if err := Migrate(t.Context(), url); err != nil {
		t.Fatalf("migrate without CREATEROLE: %v", err)
	}
	db, err := Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if warn, err := db.RowSecurityWarning(t.Context()); err != nil || !strings.Contains(warn, "binds the database user itself") {
		t.Errorf("RowSecurityWarning = %q, %v", warn, err)
	}
	assertRowSecurity(t, db)
}

// I-30: CloudNativePG's app user with CREATEROLE (docs/install/kubernetes-helm.md). PostgreSQL 16+ grants the roles
// it creates to it with ADMIN only, not SET; the migrations must still pass and the app must run as adnek_app.
func TestIntegrationRowLevelSecurityCreateRole(t *testing.T) {
	url, _ := managedPostgres(t, "CREATEROLE")
	if err := Migrate(t.Context(), url); err != nil {
		t.Fatalf("migrate with CREATEROLE: %v", err)
	}
	db, err := Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if warn, err := db.RowSecurityWarning(t.Context()); err != nil || warn != "" {
		t.Errorf("RowSecurityWarning = %q, %v, want none", warn, err)
	}
	assertRowSecurity(t, db)
}

// I-30: the roles come after the first install (CloudNativePG managed roles, or a DBA): the next migrate grants the
// tables and hands the pre-org functions to adnek_system, and the warning goes away.
func TestIntegrationRowLevelSecurityLateRoles(t *testing.T) {
	ctx := t.Context()
	url, su := managedPostgres(t, "NOCREATEROLE")
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE ROLE adnek_app NOLOGIN NOINHERIT", "CREATE ROLE adnek_system NOLOGIN NOINHERIT",
		"GRANT adnek_app, adnek_system TO app",
	} {
		if _, err := su.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("migrate after the roles: %v", err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if warn, err := db.RowSecurityWarning(ctx); err != nil || warn != "" {
		t.Errorf("RowSecurityWarning = %q, %v, want none", warn, err)
	}
	var owner string
	if err := db.Pool.QueryRow(authz.System(ctx), "SELECT pg_get_userbyid(proowner) FROM pg_proc WHERE proname = 'adnek_sites_by_ids'").Scan(&owner); err != nil || owner != "adnek_system" {
		t.Errorf("adnek_sites_by_ids owner = %q, %v, want adnek_system", owner, err)
	}
	assertRowSecurity(t, db)
}

// The roles are shared by every database of a cluster, the migration locks are not: several databases migrating at
// once (and several callers per database) must not fail on "tuple concurrently updated".
func TestIntegrationRowLevelSecurityConcurrentDatabases(t *testing.T) {
	ctx := t.Context()
	url, su := managedPostgres(t, "CREATEROLE")
	var urls []string
	for i := range 4 {
		db := fmt.Sprintf("app%d", i)
		if _, err := su.Exec(ctx, "CREATE DATABASE "+db+" OWNER app"); err != nil {
			t.Fatal(err)
		}
		u := strings.Replace(url, "/appdb?", "/"+db+"?", 1)
		urls = append(urls, u, u)
	}
	errs := make([]error, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Go(func() { errs[i] = Migrate(ctx, u) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}
