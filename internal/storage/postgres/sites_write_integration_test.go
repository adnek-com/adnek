//go:build integration

package postgres

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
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

// A tracking host is stored normalised, may serve several sites of one org, is served for the one org that verified
// it by DNS TXT (GAP-1), and shows up in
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
	// GAP-1: a pending claim blocks nobody. Org B (scoped to itself, as a request is) may set the same host; it stays
	// pending for both orgs until one proves it by DNS TXT, then the other is refused.
	bctx := authz.WithTenant(ctx, orgB.ID)
	other.TrackingHost = "analytics.example.com"
	if other, err = db.UpdateSite(bctx, orgB.ID, other); err != nil || other.TrackingHostVerified {
		t.Fatalf("pending host of another org: %+v, %v", other, err)
	}
	ca, errA := db.TrackingHostClaim(authz.WithTenant(ctx, orgA.ID), orgA.ID, "analytics.example.com")
	cb, errB := db.TrackingHostClaim(bctx, orgB.ID, "analytics.example.com")
	if errA != nil || errB != nil || ca.Verified || len(cb.Token) != 32 || ca.Token == cb.Token {
		t.Fatalf("claims = %+v %v, %+v %v", ca, errA, cb, errB)
	}
	if _, err := db.TrackingHostClaim(bctx, orgA.ID, "analytics.example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("org A's claim seen in org B's scope: %v", err)
	}
	if pending, err := db.PendingTrackingHosts(ctx, 10); err != nil || len(pending) != 2 {
		t.Errorf("pending = %+v, %v", pending, err)
	}
	if err := db.RecordHostProof(bctx, orgB.ID, "analytics.example.com", false); err != nil {
		t.Fatal(err)
	}
	if pending, _ := db.PendingTrackingHosts(ctx, 10); len(pending) != 1 || pending[0].OrgID != orgA.ID {
		t.Errorf("pending after a check = %+v, want org A's claim only (checked in the last 10 minutes)", pending)
	}
	if err := db.RecordHostProof(authz.WithTenant(ctx, orgA.ID), orgA.ID, "analytics.example.com", true); err != nil {
		t.Fatalf("first verifier: %v", err)
	}
	if err := db.RecordHostProof(bctx, orgB.ID, "analytics.example.com", true); !errors.Is(err, sites.ErrTrackingHostTaken) {
		t.Errorf("second verifier: %v, want ErrTrackingHostTaken", err)
	}
	// A site added later to the verifying org's host is verified at once (the trigger copies the claim's state).
	l2, err := db.AddSite(ctx, orgA.ID, sites.Site{Name: "L2", Domain: "x.example.com", TrackingHost: "analytics.example.com"})
	if err != nil || !l2.TrackingHostVerified {
		t.Errorf("later site of the verified org = %+v, %v", l2, err)
	}

	list, err := db.ListSitesWithPrivacy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uint32]sites.Site{}
	for _, s := range list {
		got[s.ID] = s
	}
	if got[www.ID].TrackingHost != "analytics.example.com" || !got[www.ID].TrackingHostStrict || !got[www.ID].TrackingHostVerified ||
		got[shop.ID].TrackingHost != "analytics.example.com" || got[shop.ID].TrackingHostStrict || !got[shop.ID].TrackingHostVerified ||
		got[other.ID].TrackingHost != "analytics.example.com" || got[other.ID].TrackingHostVerified {
		t.Errorf("listed = %+v", got)
	}

	shop.TrackingHost, shop.TrackingHostStrict = "", true // clearing the host also clears strict mode
	if s, err := db.UpdateSite(ctx, orgA.ID, shop); err != nil || s.TrackingHost != "" || s.TrackingHostStrict || s.TrackingHostVerified {
		t.Errorf("cleared = %+v, %v", s, err)
	}
	if byOrg, _ := db.ListSitesByOrg(ctx, orgA.ID); len(ownSites(byOrg)) != 3 || ownSites(byOrg)[0].TrackingHost != "analytics.example.com" {
		t.Errorf("ListSitesByOrg = %+v", byOrg)
	}

	// Once no site of org A uses the host (trashed sites count until purged), its claim is gone and org B can verify.
	for _, s := range []sites.Site{www, l2} {
		s.TrackingHost, s.TrackingHostStrict = "", false
		if _, err := db.UpdateSite(ctx, orgA.ID, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.TrackingHostClaim(ctx, orgA.ID, "analytics.example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("claim of an unused host: %v, want ErrNotFound", err)
	}
	if err := db.RecordHostProof(bctx, orgB.ID, "analytics.example.com", true); err != nil {
		t.Errorf("verify after the first owner left: %v", err)
	}
	if b, err := db.SitesByIDs(ctx, []uint32{other.ID}); err != nil || len(b) != 1 || !b[0].TrackingHostVerified {
		t.Errorf("org B site = %+v, %v", b, err)
	}
}

// An operator frees a verified host (docs/tracking/multi-domain.md): the old org's sites go back to pending with a
// new token (migration 00138), another org verifies, and only that org's site is served for the host. Then the two
// races of a site saved while the claim is verified: either order ends with the site verified.
func TestIntegrationTrackingHostFreed(t *testing.T) {
	ctx, _, db := setup(t)
	const host = "analytics.example.com"
	orgA, _ := db.CreateOrg(ctx, "Org A")
	orgB, _ := db.CreateOrg(ctx, "Org B")
	actx, bctx := authz.WithTenant(ctx, orgA.ID), authz.WithTenant(ctx, orgB.ID)
	if _, err := db.AddSite(ctx, orgA.ID, sites.Site{Name: "A", Domain: "www.example.com", TrackingHost: host}); err != nil {
		t.Fatal(err)
	}
	b, err := db.AddSite(ctx, orgB.ID, sites.Site{Name: "B", Domain: "shop.example.com", TrackingHost: host})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RecordHostProof(actx, orgA.ID, host, true); err != nil {
		t.Fatal(err)
	}
	old, _ := db.TrackingHostClaim(actx, orgA.ID, host)

	// The documented operator statement (with adnek.org_id = '*': every org).
	if _, err := db.Pool.Exec(ctx, `DELETE FROM tracking_host_claims WHERE host = $1 AND verified_at IS NOT NULL`, host); err != nil {
		t.Fatal(err)
	}
	if c, err := db.TrackingHostClaim(actx, orgA.ID, host); err != nil || c.Verified || c.Token == old.Token {
		t.Errorf("org A's claim after the delete = %+v, %v; want pending with a new token", c, err)
	}
	if err := db.RecordHostProof(bctx, orgB.ID, host, true); err != nil {
		t.Fatalf("org B verifies the freed host: %v", err)
	}
	list, err := db.ListSitesWithPrivacy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.TrackingHost == host && s.TrackingHostVerified != (s.ID == b.ID) {
			t.Errorf("site %d (org %d) verified = %v; only org B's site may be served", s.ID, s.OrgID, s.TrackingHostVerified)
		}
	}

	// Races (org B owns the host now): a site saved before the claim's verification commits is flagged by its second
	// statement; a site saved while an uncommitted verification holds the claim waits for it (FOR SHARE).
	const h2, h3 = "t2.example.com", "t3.example.com"
	for _, h := range []string{h2, h3} {
		if _, err := db.AddSite(ctx, orgB.ID, sites.Site{Name: h, Domain: "x." + h, TrackingHost: h}); err != nil {
			t.Fatal(err)
		}
	}
	verified := func(id uint32) bool {
		got, _ := db.SitesByIDs(ctx, []uint32{id})
		return len(got) == 1 && got[0].TrackingHostVerified
	}
	tx, err := db.Pool.Begin(bctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(bctx, `UPDATE sites SET tracking_host = $1 WHERE id = $2`, h2, b.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- db.RecordHostProof(bctx, orgB.ID, h2, true) }()
	time.Sleep(300 * time.Millisecond) // the verification waits on the claim row the site trigger locked
	if err := tx.Commit(bctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !verified(b.ID) {
		t.Errorf("site saved first: verify = %v, site verified = %v", err, verified(b.ID))
	}

	tx, err = db.Pool.Begin(bctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(bctx, `UPDATE tracking_host_claims SET verified_at = now() WHERE org_id = $1 AND host = $2`, orgB.ID, h3); err != nil {
		t.Fatal(err)
	}
	go func() {
		s := b
		s.TrackingHost = h3
		_, err := db.UpdateSite(bctx, orgB.ID, s)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond) // the site trigger waits on the uncommitted verification
	if err := tx.Commit(bctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || !verified(b.ID) {
		t.Errorf("verification first: update = %v, site verified = %v", err, verified(b.ID))
	}

	// Deleting the org cascades through its sites and claims (the claim trigger skips a deleted org).
	if err := db.DeleteOrg(ctx, orgA.ID); err != nil {
		t.Errorf("delete org A: %v", err)
	}
}
