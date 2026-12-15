//go:build integration

package postgres

import (
	"errors"
	"slices"
	"testing"

	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
)

// The alerts of a site in the trash are not evaluated (the job would warn about a missing site every minute for 30
// days); restored, they run again.
func TestIntegrationTrashedSiteAlerts(t *testing.T) {
	ctx, _, db := setup(t)
	org, _ := db.CreateOrg(ctx, "Acme")
	s, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "Shop", Domain: "shop.example"})
	a, err := db.CreateAlert(ctx, notify.Alert{OrgID: org.ID, SiteID: s.ID, Name: "Drop", Enabled: true,
		AlertRule: notify.AlertRule{Metric: "visits", Period: "day", Condition: "below", Threshold: 1}})
	if err != nil {
		t.Fatal(err)
	}
	enabled := func() bool {
		t.Helper()
		list, err := db.EnabledAlerts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(list, func(x notify.Alert) bool { return x.ID == a.ID })
	}
	if !enabled() {
		t.Fatal("alert not enabled")
	}
	if err := db.TrashSite(ctx, org.ID, s.ID); err != nil || enabled() {
		t.Errorf("alert of a trashed site evaluated (%v)", err)
	}
	if err := db.RestoreSite(ctx, org.ID, s.ID); err != nil || !enabled() {
		t.Errorf("alert of a restored site not evaluated (%v)", err)
	}
}

func TestIntegrationSiteWrites(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := db.CreateOrg(ctx, "Other")

	s, err := db.AddSite(ctx, org.ID, sites.Site{Name: " Shop ", Domain: "https://Shop.Example/x", Timezone: "Europe/Berlin", Currency: "usd"})
	if err != nil || s.Name != "Shop" || s.Domain != "shop.example" || s.Currency != "USD" || s.OrgID != org.ID || !s.VisitorLogEnabled {
		t.Fatalf("AddSite = %+v, %v", s, err)
	}
	if _, err := db.GetPrivacy(ctx, org.ID, s.ID); err != nil {
		t.Fatalf("new site has no privacy defaults: %v", err)
	}
	// Every feature of the code can be switched on (the database checks once lacked four, see 00110).
	all := s
	if err := all.SetFeatures(sites.AllFeatures); err != nil {
		t.Fatal(err)
	}
	if got, err := db.UpdateSite(ctx, org.ID, all); err != nil || len(got.FeatureList()) != len(sites.AllFeatures) {
		t.Fatalf("UpdateSite(all features) = %v, %v", got.FeatureList(), err)
	}
	if _, err := db.UpdateSite(ctx, org.ID, s); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AddSite(ctx, org.ID, sites.Site{Name: "Dup", Domain: "SHOP.example"}); !errors.Is(err, sites.ErrSiteExists) {
		t.Errorf("duplicate domain: %v, want ErrSiteExists", err)
	}
	if _, err := db.AddSite(ctx, other.ID, sites.Site{Name: "Same domain, other org", Domain: "shop.example"}); err != nil {
		t.Errorf("same domain in another org: %v", err)
	}
	if _, err := db.AddSite(ctx, org.ID, sites.Site{Name: "Bad", Domain: "a b"}); !errors.Is(err, sites.ErrInvalidSite) {
		t.Errorf("invalid domain: %v", err)
	}
	if _, err := db.AddSite(ctx, 999999, sites.Site{Name: "X", Domain: "x.example"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown org: %v", err)
	}

	blog, _ := db.AddSite(ctx, org.ID, sites.Site{Name: "Blog", Domain: "blog.example"})
	blog.Name, blog.Domain, blog.Timezone, blog.VisitorLogEnabled = "Journal", "bücher.example", "Asia/Tokyo", false
	got, err := db.UpdateSite(ctx, org.ID, blog)
	if err != nil || got.Name != "Journal" || got.Domain != "xn--bcher-kva.example" || got.Timezone != "Asia/Tokyo" || got.Currency != "EUR" ||
		got.VisitorLogEnabled {
		t.Fatalf("UpdateSite = %+v, %v", got, err)
	}
	blog.Domain = "shop.example"
	if _, err := db.UpdateSite(ctx, org.ID, blog); !errors.Is(err, sites.ErrSiteExists) {
		t.Errorf("update to taken domain: %v", err)
	}
	if _, err := db.UpdateSite(ctx, other.ID, got); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("update from foreign org: %v", err)
	}

	if _, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: s.ID, Name: "Signup", MatchType: "event_name", MatchValue: "signup"}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSite(ctx, other.ID, s.ID); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("delete from foreign org: %v", err)
	}
	if err := db.DeleteSite(ctx, org.ID, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSite(ctx, org.ID, s.ID); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if list, _ := db.ListSitesByOrg(ctx, org.ID); len(ownSites(list)) != 1 || ownSites(list)[0].ID != blog.ID {
		t.Errorf("sites after delete = %+v", list)
	}
	var goals int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM goals WHERE site_id = $1", int32(s.ID)).Scan(&goals); err != nil || goals != 0 {
		t.Errorf("goals of deleted site = %d, %v", goals, err)
	}
	// The domain is free again after the delete.
	if _, err := db.AddSite(ctx, org.ID, sites.Site{Name: "Shop again", Domain: "shop.example"}); err != nil {
		t.Errorf("re-add deleted domain: %v", err)
	}
}

// A tracking host is stored normalised, may serve several sites of one org, never sites of two orgs, and shows up in
// every site read (registry included).
func TestIntegrationSiteTrackingHost(t *testing.T) {
	ctx, _, db := setup(t)
	orgA, _ := db.CreateOrg(ctx, "Org A")
	orgB, _ := db.CreateOrg(ctx, "Org B")

	www, err := db.AddSite(ctx, orgA.ID, sites.Site{Name: "WWW", Domain: "www.example.com", TrackingHost: "https://ANALYTICS.example.com/", TrackingHostStrict: true})
	if err != nil || www.TrackingHost != "analytics.example.com" || !www.TrackingHostStrict {
		t.Fatalf("AddSite = %+v, %v", www, err)
	}
	shop, err := db.AddSite(ctx, orgA.ID, sites.Site{Name: "Shop", Domain: "shop.example.com", TrackingHost: "analytics.example.com"})
	if err != nil {
		t.Fatalf("second site of the same org on the same host: %v", err)
	}
	other, err := db.AddSite(ctx, orgB.ID, sites.Site{Name: "Site B", Domain: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	other.TrackingHost = "analytics.example.com"
	if _, err := db.UpdateSite(ctx, orgB.ID, other); !errors.Is(err, sites.ErrTrackingHostTaken) {
		t.Errorf("host of another org: %v, want ErrTrackingHostTaken", err)
	}
	if _, err := db.AddSite(ctx, orgB.ID, sites.Site{Name: "L2", Domain: "x.example.com", TrackingHost: "analytics.example.com"}); !errors.Is(err, sites.ErrTrackingHostTaken) {
		t.Errorf("AddSite with a host of another org: %v, want ErrTrackingHostTaken", err)
	}

	list, err := db.ListSitesWithPrivacy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uint32]sites.Site{}
	for _, s := range list {
		got[s.ID] = s
	}
	if got[www.ID].TrackingHost != "analytics.example.com" || !got[www.ID].TrackingHostStrict || got[shop.ID].TrackingHost != "analytics.example.com" ||
		got[shop.ID].TrackingHostStrict || got[other.ID].TrackingHost != "" {
		t.Errorf("listed = %+v", got)
	}

	shop.TrackingHost, shop.TrackingHostStrict = "", true // clearing the host also clears strict mode
	if s, err := db.UpdateSite(ctx, orgA.ID, shop); err != nil || s.TrackingHost != "" || s.TrackingHostStrict {
		t.Errorf("cleared = %+v, %v", s, err)
	}
	if byOrg, _ := db.ListSitesByOrg(ctx, orgA.ID); len(ownSites(byOrg)) != 2 || ownSites(byOrg)[0].TrackingHost != "analytics.example.com" {
		t.Errorf("ListSitesByOrg = %+v", byOrg)
	}
}
