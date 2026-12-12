//go:build integration

package postgres

import (
	"bytes"
	"context"
	"strings"
	"testing"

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
	enc, _ := old.Seal([]byte("JBSWY3DPEHPK3PXP"))
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (email, totp_secret_enc) VALUES ('a@x.example', $1), ('b@x.example', NULL)", enc); err != nil {
		t.Fatal(err)
	}
	rotated, _ := iam.NewSealer(newKey, oldKey)
	reseal := func(v []byte) ([]byte, bool, error) {
		if rotated.Current(v) {
			return nil, false, nil
		}
		pt, err := rotated.Open(v)
		if err != nil {
			return nil, false, err
		}
		out, err := rotated.Seal(pt)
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
	if pt, err := newOnly.Open(got); err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("after rotation = %q, %v", pt, err)
	}
}

// SEC-05: row-level security. A tenant-scoped context sees and writes only its org's rows even through a query
// without an org filter; an unscoped context (jobs, sessions outside org routes) sees all; pooled connections switch
// scope per use.
func TestIntegrationRowLevelSecurity(t *testing.T) {
	ctx, _, db := setup(t)
	a, _ := db.CreateOrg(ctx, "A")
	b, _ := db.CreateOrg(ctx, "B")
	sa, err := db.CreateSite(ctx, a.ID, "A site", "a.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sb, _ := db.CreateSite(ctx, b.ID, "B site", "b.example", "", "")
	count := func(ctx context.Context, q string, args ...any) (n int) {
		t.Helper()
		if err := db.Pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	scopedA := authz.WithTenant(ctx, a.ID)
	for i := range 3 { // several acquisitions: the scope follows the context, not the connection
		if n := count(scopedA, "SELECT count(*) FROM sites"); n != 1 {
			t.Fatalf("round %d: org A scope sees %d sites, want 1", i, n)
		}
		if n := count(ctx, "SELECT count(*) FROM sites"); n != 2 {
			t.Fatalf("round %d: unscoped sees %d sites, want 2", i, n)
		}
	}
	if n := count(scopedA, "SELECT count(*) FROM sites WHERE id = $1", int32(sb.ID)); n != 0 {
		t.Error("org A scope reads org B's site by id")
	}
	if list, err := db.SitesByIDs(scopedA, []uint32{sa.ID, sb.ID}); err != nil || len(list) != 1 || list[0].ID != sa.ID {
		t.Errorf("SitesByIDs under org A scope = %+v, %v", list, err)
	}
	// An org-bound principal scopes by itself.
	tok := authz.WithPrincipal(ctx, authz.Principal{Kind: authz.KindUser, OrgID: b.ID})
	if n := count(tok, "SELECT count(*) FROM sites"); n != 1 {
		t.Errorf("org-bound principal sees %d sites, want 1", n)
	}
	// Writes into another tenant fail; updates of its rows touch nothing.
	insGoal := "INSERT INTO goals (org_id, site_id, name, match_type, match_value) VALUES ($1, $2, 'x', 'path_equals', '/x')"
	if _, err := db.Pool.Exec(scopedA, insGoal, int32(b.ID), int32(sb.ID)); err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Errorf("org A scope inserting a goal into org B: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, insGoal, int32(b.ID), int32(sb.ID)); err != nil {
		t.Errorf("unscoped insert: %v", err)
	}
	if tag, err := db.Pool.Exec(scopedA, "UPDATE sites SET name = 'pwned' WHERE id = $1", int32(sb.ID)); err != nil || tag.RowsAffected() != 0 {
		t.Errorf("org A scope updated org B's site: %v %v", tag, err)
	}
	// Audit rows: scoped reads, inserts always allowed.
	if _, err := db.Pool.Exec(scopedA, "INSERT INTO audit_events (org_id, actor_type, action, outcome) VALUES (NULL, 'system', 'instance.test', 'success')"); err != nil {
		t.Errorf("audit insert under scope: %v", err)
	}
}
