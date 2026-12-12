//go:build integration

package postgres

import (
	"errors"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationFunnels(t *testing.T) {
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
	foreign, err := db.CreateSite(ctx, other.ID, "Theirs", "theirs.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	def := sites.FunnelDefinition{Steps: []sites.FunnelStep{
		{Type: sites.MatchPathEquals, Value: "/", Label: "Home"}, {Type: sites.MatchPathEquals, Value: "/signup"},
	}}
	f, err := db.CreateFunnel(ctx, sites.Funnel{OrgID: org.ID, SiteID: shop.ID, Name: " Signup ", FunnelDefinition: def})
	if err != nil || f.ID == 0 || f.Name != "Signup" || f.Mode != sites.FunnelSameVisit || len(f.Steps) != 2 || f.Steps[0].Label != "Home" {
		t.Fatalf("CreateFunnel = %+v, %v", f, err)
	}
	if _, err := db.CreateFunnel(ctx, sites.Funnel{OrgID: org.ID, SiteID: shop.ID, Name: "Signup", FunnelDefinition: def}); !errors.Is(err, sites.ErrFunnelExists) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := db.CreateFunnel(ctx, sites.Funnel{OrgID: org.ID, SiteID: foreign.ID, Name: "X", FunnelDefinition: def}); !errors.Is(err, sites.ErrFunnelNotFound) {
		t.Errorf("foreign site: %v", err)
	}
	if _, err := db.CreateFunnel(ctx, sites.Funnel{OrgID: org.ID, SiteID: shop.ID, Name: "Bad"}); !errors.Is(err, sites.ErrInvalidFunnel) {
		t.Errorf("no steps: %v", err)
	}
	f.Archived, f.Mode, f.WindowSeconds, f.StrictOrder = true, sites.FunnelAcrossVisits, 3600, true
	f.Steps = append(f.Steps, sites.FunnelStep{Type: sites.MatchEventName, Value: "signup"})
	u, err := db.UpdateFunnel(ctx, f)
	if err != nil || !u.Archived || u.Mode != sites.FunnelAcrossVisits || u.WindowSeconds != 3600 || !u.StrictOrder || len(u.Steps) != 3 {
		t.Fatalf("UpdateFunnel = %+v, %v", u, err)
	}
	if _, err := db.GetFunnel(ctx, other.ID, shop.ID, f.ID); !errors.Is(err, sites.ErrFunnelNotFound) {
		t.Errorf("other org: %v", err)
	}
	list, err := db.ListFunnelsBySite(ctx, org.ID, shop.ID)
	if err != nil || len(list) != 1 || list[0].ID != f.ID {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := db.DeleteFunnel(ctx, other.ID, shop.ID, f.ID); !errors.Is(err, sites.ErrFunnelNotFound) {
		t.Errorf("delete as other org: %v", err)
	}
	if err := db.DeleteFunnel(ctx, org.ID, shop.ID, f.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetFunnel(ctx, org.ID, shop.ID, f.ID); !errors.Is(err, sites.ErrFunnelNotFound) {
		t.Errorf("after delete: %v", err)
	}
}
