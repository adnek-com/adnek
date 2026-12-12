//go:build integration

package postgres

import (
	"errors"
	"slices"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationTracking(t *testing.T) {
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

	d, err := db.CreateCustomDimension(ctx, org.ID, sites.CustomDimension{SiteID: shop.ID, Name: " Plan ", Key: "plan", Scope: sites.ScopeVisit, Active: true})
	if err != nil || d.ID == 0 || d.Name != "Plan" || d.DimensionID() != "visit_props.plan" {
		t.Fatalf("create = %+v, %v", d, err)
	}
	if _, err := db.CreateCustomDimension(ctx, org.ID, sites.CustomDimension{SiteID: shop.ID, Name: "Other", Key: "plan", Scope: sites.ScopeAction}); !errors.Is(err, sites.ErrDimensionExists) {
		t.Errorf("duplicate key: %v", err)
	}
	if _, err := db.CreateCustomDimension(ctx, other.ID, sites.CustomDimension{SiteID: shop.ID, Name: "Steal", Key: "x", Scope: sites.ScopeAction}); !errors.Is(err, sites.ErrDimensionNotFound) {
		t.Errorf("foreign site: %v", err)
	}
	d.Scope, d.Active = sites.ScopeAction, false
	if d, err = db.UpdateCustomDimension(ctx, org.ID, d); err != nil || d.Scope != sites.ScopeAction || d.Active {
		t.Fatalf("update = %+v, %v", d, err)
	}
	if list, err := db.ListCustomDimensions(ctx, org.ID, shop.ID); err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	if err := db.DeleteCustomDimension(ctx, other.ID, shop.ID, d.ID); !errors.Is(err, sites.ErrDimensionNotFound) {
		t.Errorf("foreign delete: %v", err)
	}
	if err := db.DeleteCustomDimension(ctx, org.ID, shop.ID, d.ID); err != nil {
		t.Fatal(err)
	}

	if p, err := db.GetSearchParams(ctx, org.ID, shop.ID); err != nil || !slices.Equal(p, sites.DefaultSearchParams) {
		t.Fatalf("default search params = %v, %v", p, err)
	}
	if p, err := db.UpdateSearchParams(ctx, org.ID, shop.ID, []string{" Term ", "q"}); err != nil || !slices.Equal(p, []string{"term", "q"}) {
		t.Fatalf("update search params = %v, %v", p, err)
	}
	if _, err := db.UpdateSearchParams(ctx, other.ID, shop.ID, []string{"q"}); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("foreign search params: %v", err)
	}

	// The registry sees the search parameters and the two privacy switches.
	pr, err := db.GetPrivacy(ctx, org.ID, shop.ID)
	if err != nil || pr.CrossDomain || pr.UserIDEnabled {
		t.Fatalf("default privacy = %+v, %v", pr, err)
	}
	pr.CrossDomain, pr.UserIDEnabled = true, true
	if _, err := db.UpdatePrivacy(ctx, org.ID, shop.ID, pr); err != nil {
		t.Fatal(err)
	}
	all, err := db.ListSitesWithPrivacy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(s sites.Site) bool { return s.ID == shop.ID })
	if s := all[i]; s.SearchParams != "term,q" || !s.Privacy.CrossDomain || !s.Privacy.UserIDEnabled {
		t.Errorf("registry site = %+v, privacy %+v", s, s.Privacy)
	}
}
