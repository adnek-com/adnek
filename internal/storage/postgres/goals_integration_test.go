//go:build integration

package postgres

import (
	"errors"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestIntegrationGoals(t *testing.T) {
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
	foreign, err := db.CreateSite(ctx, other.ID, "Blog", "blog.example", "", "")
	if err != nil {
		t.Fatal(err)
	}

	v := 12.3456
	g, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: shop.ID, Name: " Signup ", MatchType: sites.MatchPathEquals, MatchValue: "/signup", Value: &v})
	if err != nil || g.ID == 0 || g.Name != "Signup" || g.OrgID != org.ID || g.Value == nil || *g.Value != v || g.Archived || g.CreatedAt.IsZero() {
		t.Fatalf("CreateGoal = %+v, %v", g, err)
	}
	if _, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: shop.ID, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "x"}); !errors.Is(err, sites.ErrGoalExists) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: foreign.ID, Name: "Steal", MatchType: sites.MatchEventName, MatchValue: "x"}); !errors.Is(err, sites.ErrGoalNotFound) {
		t.Errorf("foreign site: %v", err)
	}
	if _, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: shop.ID, Name: "Bad", MatchType: sites.MatchPathEquals, MatchValue: "nopath"}); !errors.Is(err, sites.ErrInvalidGoal) {
		t.Errorf("invalid: %v", err)
	}
	// Migration 00026: visit goals and manual goals (empty match_value) are stored.
	for _, g := range []sites.Goal{{SiteID: shop.ID, Name: "Long visit", MatchType: sites.MatchVisitDuration, MatchValue: "120"},
		{SiteID: shop.ID, Name: "Deep visit", MatchType: sites.MatchPagesPerVisit, MatchValue: "3"},
		{SiteID: shop.ID, Name: "Lead", MatchType: sites.MatchManual}} {
		got, err := db.CreateGoal(ctx, org.ID, g)
		if err != nil || got.MatchType != g.MatchType || got.MatchValue != g.MatchValue {
			t.Errorf("CreateGoal(%s) = %+v, %v", g.MatchType, got, err)
		}
		_ = db.DeleteGoal(ctx, org.ID, shop.ID, got.ID) // the list checks below expect their own goals
	}
	ev, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: shop.ID, Name: "Event", MatchType: sites.MatchEventName, MatchValue: "signup"})
	if err != nil || ev.Value != nil {
		t.Fatalf("CreateGoal(no value) = %+v, %v", ev, err)
	}
	if _, err := db.CreateGoal(ctx, other.ID, sites.Goal{SiteID: foreign.ID, Name: "Theirs", MatchType: sites.MatchEventName, MatchValue: "x"}); err != nil {
		t.Fatal(err)
	}

	g.Archived, g.Value, g.MatchType, g.MatchValue = true, nil, sites.MatchPathStartsWith, "/sign"
	upd, err := db.UpdateGoal(ctx, org.ID, g)
	if err != nil || !upd.Archived || upd.Value != nil || upd.MatchValue != "/sign" || !upd.UpdatedAt.After(g.UpdatedAt) && !upd.UpdatedAt.Equal(g.UpdatedAt) {
		t.Fatalf("UpdateGoal = %+v, %v", upd, err)
	}
	if _, err := db.UpdateGoal(ctx, other.ID, upd); !errors.Is(err, sites.ErrGoalNotFound) {
		t.Errorf("update from another org: %v", err)
	}
	ev.Name = "Signup"
	if _, err := db.UpdateGoal(ctx, org.ID, ev); !errors.Is(err, sites.ErrGoalExists) {
		t.Errorf("rename to a taken name: %v", err)
	}

	list, err := db.ListGoalsBySite(ctx, org.ID, shop.ID)
	if err != nil || len(list) != 2 || list[0].Name != "Event" || list[1].Name != "Signup" {
		t.Fatalf("ListGoalsBySite = %+v, %v (active first)", list, err)
	}
	if list, _ := db.ListGoalsBySite(ctx, org.ID, foreign.ID); len(list) != 0 {
		t.Errorf("foreign site goals leak: %+v", list)
	}
	all, err := db.ListGoalsByOrg(ctx, org.ID)
	if err != nil || len(all) != 2 {
		t.Fatalf("ListGoalsByOrg = %+v, %v", all, err)
	}
	if got, err := db.GetGoal(ctx, org.ID, shop.ID, ev.ID); err != nil || got.Name != "Event" {
		t.Errorf("GetGoal = %+v, %v", got, err)
	}
	if _, err := db.GetGoal(ctx, other.ID, shop.ID, ev.ID); !errors.Is(err, sites.ErrGoalNotFound) {
		t.Errorf("GetGoal from another org: %v", err)
	}
	if err := db.DeleteGoal(ctx, other.ID, shop.ID, ev.ID); !errors.Is(err, sites.ErrGoalNotFound) {
		t.Errorf("delete from another org: %v", err)
	}
	if err := db.DeleteGoal(ctx, org.ID, shop.ID, ev.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteGoal(ctx, org.ID, shop.ID, ev.ID); !errors.Is(err, sites.ErrGoalNotFound) {
		t.Errorf("second delete: %v", err)
	}
}
