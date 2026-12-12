//go:build integration

package postgres

import (
	"errors"
	"slices"
	"testing"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationReportsAnnotationsRollups(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Agency")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	shop, _ := db.CreateSite(ctx, org.ID, "Shop", "shop.example", "", "")
	blog, _ := db.CreateSite(ctx, org.ID, "Blog", "blog.example", "", "")
	foreign, _ := db.CreateSite(ctx, other.ID, "Theirs", "theirs.example", "", "")
	ana, err := db.CreateUser(ctx, iam.User{Email: "ana@example.com", Name: "Ana", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	bob, _ := db.CreateUser(ctx, iam.User{Email: "bob@example.com", Status: "active", Locale: "en"})
	asAna, asBob := sites.Owner{UserID: ana.ID}, sites.Owner{UserID: bob.ID}

	// Saved reports: private ones only for their creator, definitions round-trip.
	def := sites.ReportDefinition{Metrics: []string{"visits"}, Dimensions: []string{"visit_weekday", "visit_hour"}, Chart: "heatmap"}
	priv, err := db.CreateCustomReport(ctx, sites.CustomReport{OrgID: org.ID, SiteID: shop.ID, Name: " Heat ", Definition: def,
		Visibility: sites.SegmentPrivate, Owner: asAna})
	if err != nil || priv.Name != "Heat" || priv.Definition.Chart != "heatmap" || len(priv.Definition.Dimensions) != 2 {
		t.Fatalf("CreateCustomReport = %+v, %v", priv, err)
	}
	if _, err := db.CreateCustomReport(ctx, sites.CustomReport{OrgID: org.ID, SiteID: foreign.ID, Name: "x", Definition: def,
		Visibility: sites.SegmentOrg, Owner: asAna}); !errors.Is(err, sites.ErrReportNotFound) {
		t.Errorf("report on another org's site: %v", err)
	}
	if list, _ := db.ListCustomReports(ctx, org.ID, shop.ID, asBob); len(list) != 0 {
		t.Errorf("bob sees ana's private report: %+v", list)
	}
	priv.Visibility = sites.SegmentOrg
	if _, err := db.UpdateCustomReport(ctx, priv); err != nil {
		t.Fatal(err)
	}
	if list, _ := db.ListCustomReports(ctx, org.ID, shop.ID, asBob); len(list) != 1 {
		t.Errorf("shared report not listed for bob: %+v", list)
	}
	if err := db.DeleteCustomReport(ctx, other.ID, priv.ID); !errors.Is(err, sites.ErrReportNotFound) {
		t.Errorf("delete from another org: %v", err)
	}

	// Annotations: ranges overlap the queried period, the author is named.
	a, err := db.CreateAnnotation(ctx, sites.Annotation{OrgID: org.ID, SiteID: shop.ID, Day: "2026-12-01", Note: "Deploy v2",
		Visibility: sites.SegmentOrg, Owner: asAna})
	if err != nil || a.Author != "Ana" || a.EndDay != "" {
		t.Fatalf("CreateAnnotation = %+v, %v", a, err)
	}
	if _, err := db.CreateAnnotation(ctx, sites.Annotation{OrgID: org.ID, SiteID: blog.ID, Day: "2026-11-28", EndDay: "2026-12-02",
		Note: "Campaign", Visibility: sites.SegmentPrivate, Owner: asBob}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateAnnotation(ctx, sites.Annotation{OrgID: org.ID, SiteID: shop.ID, Day: "2026-12-05", EndDay: "2026-12-01",
		Note: "bad", Visibility: sites.SegmentOrg}); !errors.Is(err, sites.ErrInvalidAnnotation) {
		t.Errorf("end before day: %v", err)
	}
	got, err := db.ListAnnotations(ctx, org.ID, []uint32{shop.ID, blog.ID}, "2026-12-01", "2026-12-31", asBob)
	if err != nil || len(got) != 2 {
		t.Fatalf("ListAnnotations (bob) = %+v, %v", got, err)
	}
	if got, _ := db.ListAnnotations(ctx, org.ID, []uint32{shop.ID, blog.ID}, "2026-12-01", "2026-12-31", asAna); len(got) != 1 {
		t.Errorf("ana sees bob's private note: %+v", got)
	}
	a.Note, a.EndDay = "Deploy v2.1", "2026-12-02"
	if a, err = db.UpdateAnnotation(ctx, a); err != nil || a.Note != "Deploy v2.1" || a.EndDay != "2026-12-02" {
		t.Errorf("UpdateAnnotation = %+v, %v", a, err)
	}

	// Roll-ups: no domain, members only real sites of the org, hidden from the collector's registry.
	id, err := db.CreateRollup(ctx, sites.Site{OrgID: org.ID, Name: "Portfolio", Timezone: "Europe/Berlin", Currency: "EUR"},
		[]uint32{shop.ID, blog.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateRollup(ctx, sites.Site{OrgID: org.ID, Name: "Second", Timezone: "UTC", Currency: "EUR"},
		[]uint32{shop.ID, blog.ID}); err != nil {
		t.Errorf("a second roll-up (both without a domain): %v", err)
	}
	if _, err := db.CreateRollup(ctx, sites.Site{OrgID: org.ID, Name: "Bad", Timezone: "UTC", Currency: "EUR"},
		[]uint32{shop.ID, foreign.ID}); !errors.Is(err, sites.ErrInvalidRollup) {
		t.Errorf("foreign member: %v", err)
	}
	if err := db.UpdateRollup(ctx, sites.Site{ID: id, OrgID: org.ID, Name: "Portfolio", Timezone: "UTC", Currency: "EUR"},
		[]uint32{shop.ID, id}); !errors.Is(err, sites.ErrInvalidRollup) {
		t.Errorf("roll-up as its own member: %v", err)
	}
	m, err := db.RollupsByIDs(ctx, []uint32{shop.ID, id})
	if err != nil || len(m) != 1 || !slices.Equal(m[id], []uint32{shop.ID, blog.ID}) {
		t.Errorf("RollupsByIDs = %v, %v", m, err)
	}
	tracked, err := db.ListTrackedSitesWithPrivacy(ctx)
	if err != nil || slices.ContainsFunc(tracked, func(s sites.Site) bool { return s.ID == id }) {
		t.Errorf("registry lists the roll-up: %v", err)
	}
	if err := db.DeleteSite(ctx, org.ID, blog.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := db.Rollups(ctx, org.ID); !slices.Equal(m[id], []uint32{shop.ID}) {
		t.Errorf("deleted member still listed: %v", m)
	}
}
