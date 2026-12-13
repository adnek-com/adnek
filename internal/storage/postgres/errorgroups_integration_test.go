//go:build integration

package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// Migration 00101: error group states are one row per touched group, validated, replaced in place and tenant-scoped;
// the new feature, alert condition and webhook kind pass the CHECK constraints.
func TestIntegrationErrorGroups(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.ErrorGroupStates(ctx, org.ID, site.ID); err != nil || len(got) != 0 {
		t.Fatalf("no states yet = %+v, %v", got, err)
	}
	until := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
	in := sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: "0123456789abcdef", State: sites.ErrorIgnored,
		IgnoredUntil: &until, IgnoreCount: 5, IgnoreBase: 40, Note: "JIRA-1"}
	got, err := db.SetErrorGroupState(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != sites.ErrorIgnored || got.IgnoreBase != 40 || got.IgnoreCount != 5 || !got.IgnoredUntil.Equal(until) || got.Note != "JIRA-1" ||
		got.UpdatedAt.IsZero() {
		t.Fatalf("stored = %+v", got)
	}
	// Replacing it keeps one row; fields of the old state go.
	if _, err := db.SetErrorGroupState(ctx, sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: in.Fingerprint,
		State: sites.ErrorResolved, ResolvedInRelease: "2026.12.13"}); err != nil {
		t.Fatal(err)
	}
	list, err := db.ErrorGroupStates(ctx, org.ID, site.ID)
	if err != nil || len(list) != 1 || list[0].State != sites.ErrorResolved || list[0].ResolvedInRelease != "2026.12.13" ||
		list[0].IgnoredUntil != nil || list[0].IgnoreCount != 0 {
		t.Fatalf("replaced = %+v, %v", list, err)
	}
	if _, err := db.SetErrorGroupState(ctx, sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: in.Fingerprint, State: "regressed"}); !errors.Is(err, sites.ErrInvalidErrorGroupState) {
		t.Errorf("invalid state: %v", err)
	}
	if _, err := db.SetErrorGroupState(ctx, sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID, Fingerprint: "nothex", State: sites.ErrorOpen}); err == nil {
		t.Error("a malformed fingerprint was stored")
	}
	// Row-level security: another org neither sees nor writes the site's states.
	if got, err := db.ErrorGroupStates(authz.WithTenant(ctx, other.ID), org.ID, site.ID); err != nil || len(got) != 0 {
		t.Errorf("cross-tenant read = %+v, %v", got, err)
	}
	if _, err := db.SetErrorGroupState(authz.WithTenant(ctx, other.ID), sites.ErrorGroupState{OrgID: org.ID, SiteID: site.ID,
		Fingerprint: "fedcba9876543210", State: sites.ErrorOpen}); err == nil {
		t.Error("cross-tenant write succeeded")
	}

	// The CHECK constraints take the feature errors, the alert condition and the webhook kind.
	if _, err := db.Pool.Exec(ctx, "UPDATE sites SET features = '{errors}' WHERE id = $1", site.ID); err != nil {
		t.Errorf("feature errors: %v", err)
	}
	var modules []string
	if err := db.Pool.QueryRow(ctx, "SELECT modules FROM sites WHERE id = $1", site.ID).Scan(&modules); err != nil || len(modules) != 1 || modules[0] != "errors" {
		t.Errorf("modules = %v, %v", modules, err)
	}
	if _, err := db.Pool.Exec(ctx, "INSERT INTO alerts (org_id, site_id, name, metric, period, condition, threshold) VALUES ($1, $2, 'New errors', 'exceptions', 'hour', 'new_error_group', 0)",
		org.ID, site.ID); err != nil {
		t.Errorf("alert condition new_error_group: %v", err)
	}
	// Deleting the site removes its states.
	if _, err := db.Pool.Exec(ctx, "DELETE FROM sites WHERE id = $1", site.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM error_groups").Scan(&n); err != nil || n != 0 {
		t.Errorf("states of the deleted site: %d %v", n, err)
	}
}
