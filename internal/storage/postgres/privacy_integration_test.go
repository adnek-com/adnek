//go:build integration

package postgres

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationPrivacy(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := db.CreateOrg(ctx, "Other")
	s, err := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := db.CreateSite(ctx, other.ID, "Theirs", "o.example", "", "")

	p, err := db.GetPrivacy(ctx, org.ID, s.ID)
	if err != nil || p.RetentionMonths != 25 || !p.RespectDNT || p.StoreIPNone || p.ExcludedIPs == nil || p.RetentionRanAt != nil ||
		p.ConsentMode != sites.ConsentOptional || p.LocationDetail != sites.LocationCity || p.Preset() != "standard" {
		t.Fatalf("defaults = %+v, %v", p, err)
	}

	p.RetentionMonths, p.StoreIPNone = 6, true
	p.ExcludedIPs = []string{"10.9.8.7/8", "2001:db8::1"}
	p.ExcludedUserAgents = []string{"Pingdom"}
	p.ExcludedQueryParams = []string{"gclid"}
	p.ConsentMode, p.LocationDetail = sites.ConsentRequired, sites.LocationCountry
	rules := []sites.URLRule{{Pattern: `^/workouts/\d+`, Replacement: "/workouts/:id"}, {Pattern: `^/u/[^/]+`, Replacement: "/u/:name"}}
	p.URLRules = rules
	got, err := db.UpdatePrivacy(ctx, org.ID, s.ID, p)
	if err != nil || !slices.Equal(got.ExcludedIPs, []string{"10.0.0.0/8", "2001:db8::1/128"}) ||
		!slices.Equal(got.ExcludedUserAgents, []string{"pingdom"}) || got.RetentionMonths != 6 || !got.StoreIPNone ||
		got.ConsentMode != sites.ConsentRequired || got.LocationDetail != sites.LocationCountry || !slices.Equal(got.URLRules, rules) {
		t.Fatalf("updated = %+v, %v", got, err)
	}
	if _, err := db.UpdatePrivacy(ctx, org.ID, foreign.ID, p); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("foreign update: %v", err)
	}
	if _, err := db.GetPrivacy(ctx, org.ID, foreign.ID); !errors.Is(err, sites.ErrSiteNotFound) {
		t.Errorf("foreign get: %v", err)
	}
	if _, err := db.UpdatePrivacy(ctx, org.ID, s.ID, sites.Privacy{RetentionMonths: 7}); !errors.Is(err, sites.ErrInvalidPrivacy) {
		t.Errorf("invalid: %v", err)
	}

	list, err := db.ListSitesWithPrivacy(ctx)
	list = ownSites(list)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	for _, x := range list {
		want := 25
		if x.ID == s.ID {
			want = 6
		}
		if x.Privacy == nil || x.Privacy.RetentionMonths != want || (x.ID == s.ID) != (len(x.Privacy.URLRules) == 2) {
			t.Errorf("site %d privacy = %+v", x.ID, x.Privacy)
		}
	}

	today := time.Now().UTC().Truncate(24 * time.Hour)
	due, err := db.RetentionDue(ctx, today)
	if err != nil || len(due) != 2 {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if err := db.MarkRetentionRan(ctx, s.ID, today.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if due, _ = db.RetentionDue(ctx, today); len(due) != 1 || due[0].ID != foreign.ID {
		t.Errorf("due after mark = %+v", due)
	}
	if p, _ = db.GetPrivacy(ctx, org.ID, s.ID); p.RetentionRanAt == nil {
		t.Error("retention_ran_at not reported")
	}

	unlock, ok, err := db.TryAdvisoryLock(ctx, 42)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, ok2, _ := db.TryAdvisoryLock(ctx, 42); ok2 {
		t.Error("second session got a held lock")
	}
	unlock()
	unlock2, ok, err := db.TryAdvisoryLock(ctx, 42)
	if err != nil || !ok {
		t.Fatalf("relock: %v %v", ok, err)
	}
	unlock2()
}
