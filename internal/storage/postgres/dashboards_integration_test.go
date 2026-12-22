//go:build integration

package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationDashboards(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	shop, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	blog, err := db.CreateSite(ctx, org.ID, "Blog", "blog.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := db.CreateSite(ctx, other.ID, "Theirs", "theirs.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ana, err := db.CreateUser(ctx, iam.User{Email: "ana@example.com", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	asAna, asBob := sites.Owner{UserID: ana.ID}, sites.Owner{UserID: ana.ID + 1000}
	widgets := []sites.Widget{
		{ID: "k", Type: sites.WidgetKPI, W: 12, H: 2, Metrics: []string{"visitors"}},
		{ID: "b", Type: sites.WidgetBreakdown, Y: 2, W: 6, H: 6, Metrics: []string{"visitors"}, Dimension: "channel"},
	}

	mine, err := db.CreateDashboard(ctx, sites.Dashboard{OrgID: org.ID, SiteID: &shop.ID, Name: " Mine ", Widgets: widgets, Visibility: sites.SegmentPrivate, Owner: asAna})
	if err != nil || mine.ID == 0 || mine.Name != "Mine" || len(mine.Widgets) != 2 || mine.Widgets[1].Limit != 10 {
		t.Fatalf("CreateDashboard = %+v, %v", mine, err)
	}
	all, err := db.CreateDashboard(ctx, sites.Dashboard{OrgID: org.ID, Name: "All", Visibility: sites.SegmentOrg, Owner: asAna})
	if err != nil || all.SiteID != nil || all.Widgets == nil {
		t.Fatalf("all-sites = %+v, %v", all, err)
	}
	if _, err := db.CreateDashboard(ctx, sites.Dashboard{OrgID: org.ID, SiteID: &foreign.ID, Name: "Steal", Visibility: sites.SegmentOrg}); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("site of another org: %v", err)
	}
	if _, err := db.CreateDashboard(ctx, sites.Dashboard{OrgID: org.ID, SiteID: &shop.ID, Name: "x", Visibility: sites.SegmentPrivate}); !errors.Is(err, sites.ErrInvalidDashboard) {
		t.Errorf("private without owner: %v", err)
	}

	list := func(site uint32, o sites.Owner) []string {
		ds, err := db.ListDashboards(ctx, org.ID, site, o)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, d := range ds {
			names = append(names, d.Name)
		}
		return names
	}
	if got := list(shop.ID, asAna); len(got) != 2 || got[0] != "All" || got[1] != "Mine" {
		t.Errorf("ana on shop = %v", got)
	}
	if got := list(shop.ID, asBob); len(got) != 1 || got[0] != "All" {
		t.Errorf("bob on shop = %v (private leaked?)", got)
	}
	if got := list(blog.ID, asAna); len(got) != 1 {
		t.Errorf("ana on blog = %v", got)
	}

	mine.Name, mine.Visibility = "Renamed", sites.SegmentOrg
	mine.Widgets = mine.Widgets[:1]
	up, err := db.UpdateDashboard(ctx, mine)
	if err != nil || up.Name != "Renamed" || len(up.Widgets) != 1 || !up.UpdatedAt.After(mine.CreatedAt.Add(-time.Second)) {
		t.Fatalf("UpdateDashboard = %+v, %v", up, err)
	}
	wrongOrg := up
	wrongOrg.OrgID = other.ID
	if _, err := db.UpdateDashboard(ctx, wrongOrg); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("update via other org: %v", err)
	}

	// Share links: hashed token, frozen options, revocation, expiry.
	exp := time.Now().Add(time.Hour)
	sh, err := db.CreateDashboardShare(ctx, sites.DashboardShare{OrgID: org.ID, DashboardID: up.ID, SiteID: shop.ID, TokenHash: "h1", Hint: "abcd",
		Period: "custom", From: "2026-01-01", To: "2026-01-31", Compare: "off", Filter: "country==DE",
		EmbedOrigins: []string{"https://example.com"}, Owner: asAna, ExpiresAt: &exp})
	if err != nil || sh.ID == 0 || sh.From != "2026-01-01" || sh.To != "2026-01-31" || len(sh.EmbedOrigins) != 1 {
		t.Fatalf("CreateDashboardShare = %+v, %v", sh, err)
	}
	if _, err := db.CreateDashboardShare(ctx, sites.DashboardShare{OrgID: other.ID, DashboardID: up.ID, SiteID: foreign.ID, TokenHash: "h2", Period: "30d", Compare: "off"}); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("share another org's dashboard: %v", err)
	}
	if _, err := db.CreateDashboardShare(ctx, sites.DashboardShare{OrgID: org.ID, DashboardID: up.ID, SiteID: foreign.ID, TokenHash: "h3", Period: "30d", Compare: "off"}); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("share with a foreign site: %v", err)
	}
	gs, gd, err := db.DashboardShareByToken(ctx, "h1")
	if err != nil || gs.ID != sh.ID || gd.ID != up.ID || gs.LastUsedAt == nil {
		t.Fatalf("DashboardShareByToken = %+v %+v, %v", gs, gd, err)
	}
	if _, _, err := db.DashboardShareByToken(ctx, "nope"); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("unknown token: %v", err)
	}
	expired := time.Now().Add(-time.Minute)
	old, err := db.CreateDashboardShare(ctx, sites.DashboardShare{OrgID: org.ID, DashboardID: up.ID, SiteID: shop.ID, TokenHash: "h4", Hint: "x", Period: "30d", Compare: "off", ExpiresAt: &expired})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.DashboardShareByToken(ctx, "h4"); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("expired token: %v", err)
	}
	if shares, err := db.ListDashboardShares(ctx, org.ID, up.ID); err != nil || len(shares) != 2 {
		t.Errorf("ListDashboardShares = %d, %v", len(shares), err)
	}
	if _, err := db.RevokeDashboardShare(ctx, other.ID, up.ID, sh.ID); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("revoke via other org: %v", err)
	}
	if r, err := db.RevokeDashboardShare(ctx, org.ID, up.ID, sh.ID); err != nil || r.RevokedAt == nil {
		t.Fatalf("revoke = %+v, %v", r, err)
	}
	if _, err := db.RevokeDashboardShare(ctx, org.ID, up.ID, sh.ID); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("revoke twice: %v", err)
	}
	if _, _, err := db.DashboardShareByToken(ctx, "h1"); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("revoked token: %v", err)
	}
	if shares, _ := db.ListDashboardShares(ctx, org.ID, up.ID); len(shares) != 1 || shares[0].ID != old.ID {
		t.Errorf("after revoke = %+v", shares)
	}

	if err := db.DeleteDashboard(ctx, other.ID, up.ID); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("delete via other org: %v", err)
	}
	if err := db.DeleteDashboard(ctx, org.ID, up.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetDashboard(ctx, org.ID, up.ID); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("get deleted: %v", err)
	}
	if _, _, err := db.DashboardShareByToken(ctx, "h4"); !errors.Is(err, sites.ErrDashboardNotFound) {
		t.Errorf("share of a deleted dashboard: %v", err)
	}
}
