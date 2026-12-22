//go:build integration

package postgres

import (
	"errors"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationSegments(t *testing.T) {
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
	bob, err := db.CreateUser(ctx, iam.User{Email: "bob@example.com", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	sa, err := db.CreateServiceAccount(ctx, iam.ServiceAccount{OrgID: org.ID, Name: "ci", Kind: "integration", Role: authz.RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	asAna, asBob, asSA := sites.Owner{UserID: ana.ID}, sites.Owner{UserID: bob.ID}, sites.Owner{ServiceAccountID: sa.ID}

	mk := func(site *uint32, name, vis string, o sites.Owner) (sites.Segment, error) {
		return db.CreateSegment(ctx, sites.Segment{OrgID: org.ID, SiteID: site, Name: name, Filter: "country==DE", Visibility: vis, Owner: o})
	}
	shared, err := mk(&shop.ID, " Germany ", sites.SegmentOrg, asAna)
	if err != nil || shared.ID == 0 || shared.Name != "Germany" || shared.SiteID == nil || *shared.SiteID != shop.ID || shared.Owner != asAna {
		t.Fatalf("CreateSegment = %+v, %v", shared, err)
	}
	all, err := mk(nil, "Everywhere", sites.SegmentOrg, asBob)
	if err != nil || all.SiteID != nil {
		t.Fatalf("all-sites = %+v, %v", all, err)
	}
	if _, err := mk(&shop.ID, "Mine", sites.SegmentPrivate, asAna); err != nil {
		t.Fatal(err)
	}
	if _, err := mk(&shop.ID, "Mine", sites.SegmentPrivate, asBob); err != nil {
		t.Errorf("same private name, other user: %v", err)
	}
	if _, err := mk(&shop.ID, "Mine", sites.SegmentPrivate, asSA); err != nil {
		t.Errorf("same private name, service account: %v", err)
	}
	if _, err := mk(&blog.ID, "Germany", sites.SegmentOrg, asBob); !errors.Is(err, sites.ErrSegmentExists) {
		t.Errorf("duplicate shared name: %v", err)
	}
	if _, err := mk(&shop.ID, "Mine", sites.SegmentPrivate, asAna); !errors.Is(err, sites.ErrSegmentExists) {
		t.Errorf("duplicate private name: %v", err)
	}
	if _, err := mk(&foreign.ID, "Steal", sites.SegmentOrg, asAna); !errors.Is(err, sites.ErrSegmentNotFound) {
		t.Errorf("site of another org: %v", err)
	}
	if _, err := mk(&shop.ID, "Nobody", sites.SegmentPrivate, sites.Owner{}); !errors.Is(err, sites.ErrInvalidSegment) {
		t.Errorf("private without owner: %v", err)
	}
	if _, err := mk(&shop.ID, "", sites.SegmentOrg, asAna); !errors.Is(err, sites.ErrInvalidSegment) {
		t.Errorf("empty name: %v", err)
	}
	if _, err := mk(&blog.ID, "Blog only", sites.SegmentOrg, asAna); err != nil {
		t.Fatal(err)
	}

	names := func(list []sites.Segment, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		s := ""
		for _, x := range list {
			s += x.Name + "|"
		}
		return s
	}
	if got := names(db.ListSegments(ctx, org.ID, shop.ID, asAna)); got != "Everywhere|Germany|Mine|" {
		t.Errorf("ana on shop = %s", got)
	}
	if got := names(db.ListSegments(ctx, org.ID, blog.ID, asSA)); got != "Blog only|Everywhere|" {
		t.Errorf("service account on blog = %s", got)
	}
	if got := names(db.ListSegments(ctx, other.ID, shop.ID, asAna)); got != "" {
		t.Errorf("shop listed under another org = %s", got)
	}

	shared.Name, shared.Visibility, shared.Filter, shared.Description = "DE", sites.SegmentPrivate, "country==AT", "Austria now"
	upd, err := db.UpdateSegment(ctx, shared)
	if err != nil || upd.Name != "DE" || upd.Visibility != sites.SegmentPrivate || upd.Filter != "country==AT" || upd.Owner != asAna || upd.UpdatedAt.Before(upd.CreatedAt) {
		t.Fatalf("UpdateSegment = %+v, %v", upd, err)
	}
	shared.OrgID = other.ID
	if _, err := db.UpdateSegment(ctx, shared); !errors.Is(err, sites.ErrSegmentNotFound) {
		t.Errorf("update from another org: %v", err)
	}
	if err := db.DeleteSegment(ctx, other.ID, all.ID); !errors.Is(err, sites.ErrSegmentNotFound) {
		t.Errorf("delete from another org: %v", err)
	}
	if got, err := db.GetSegment(ctx, org.ID, all.ID); err != nil || got.OrgID != org.ID || got.Owner != asBob {
		t.Errorf("GetSegment = %+v, %v", got, err)
	}
	if _, err := db.GetSegment(ctx, other.ID, all.ID); !errors.Is(err, sites.ErrSegmentNotFound) { // scoped by org_id, not only RLS
		t.Errorf("GetSegment from another org: %v", err)
	}
	if err := db.DeleteSegment(ctx, org.ID, all.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetSegment(ctx, org.ID, all.ID); !errors.Is(err, sites.ErrSegmentNotFound) {
		t.Errorf("deleted segment: %v", err)
	}
	if err := db.DeleteSite(ctx, org.ID, blog.ID); err != nil {
		t.Fatal(err)
	}
	if got := names(db.ListSegments(ctx, org.ID, blog.ID, asAna)); got != "" {
		t.Errorf("segments survive their site: %s", got)
	}
}

// TestIntegrationSiteConfigCounts: the batched counts of get_org_state equal the lengths of the per-site lists, for
// each owner (private segments count for their owner only).
func TestIntegrationSiteConfigCounts(t *testing.T) {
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
	for _, s := range []sites.Segment{
		{OrgID: org.ID, SiteID: &shop.ID, Name: "Shared", Filter: "country==DE", Visibility: sites.SegmentOrg, Owner: asAna},
		{OrgID: org.ID, SiteID: &shop.ID, Name: "Mine", Filter: "country==DE", Visibility: sites.SegmentPrivate, Owner: asAna},
		{OrgID: org.ID, Name: "Everywhere", Filter: "country==DE", Visibility: sites.SegmentOrg, Owner: asAna},
	} {
		if _, err := db.CreateSegment(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: blog.ID, Name: "Read", MatchType: sites.MatchPathEquals, MatchValue: "/"}); err != nil {
		t.Fatal(err)
	}
	for _, o := range []sites.Owner{asAna, asBob} {
		got, err := db.SiteConfigCounts(ctx, org.ID, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got[foreign.ID]; ok || got[shop.ID] == nil || got[blog.ID] == nil {
			t.Errorf("owner %+v: counts %v, foreign site %v", o, got, ok)
		}
		for _, s := range []uint32{shop.ID, blog.ID} {
			segs, _ := db.ListSegments(ctx, org.ID, s, o)
			goals, _ := db.ListGoalsBySite(ctx, org.ID, s)
			dash, _ := db.ListDashboards(ctx, org.ID, s, o)
			if n := got[s]; len(n) != 6 || n[0] != int64(len(goals)) || n[2] != int64(len(segs)) || n[3] != int64(len(dash)) {
				t.Errorf("owner %+v, site %d: counts %v, lists goals %d segments %d dashboards %d", o, s, n, len(goals), len(segs), len(dash))
			}
		}
	}
}
