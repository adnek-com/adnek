//go:build integration

package postgres

import (
	"errors"
	"reflect"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// Migration 00060: goal conditions, value mode and path patterns round-trip; calculated metrics are per org.
func TestIntegrationGoalConditionsAndCalculatedMetrics(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	site, err := db.CreateSite(ctx, org.ID, "App", "app.example", "", "")
	if err != nil {
		t.Fatal(err)
	}

	conds := []sites.PropCondition{{Key: "plan", Op: "eq", Value: "pro"}, {Key: "src", Op: "contains", Value: "x' OR 1=1 --"}}
	g, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: site.ID, Name: "Pro", MatchType: sites.MatchEventName, MatchValue: "sub",
		Conditions: conds, ValueMode: sites.ValueEvent})
	if err != nil || !reflect.DeepEqual(g.Conditions, conds) || g.ValueMode != sites.ValueEvent {
		t.Fatalf("CreateGoal = %+v, %v", g, err)
	}
	got, err := db.GetGoal(ctx, org.ID, site.ID, g.ID)
	if err != nil || !reflect.DeepEqual(got.Conditions, conds) || got.ValueMode != sites.ValueEvent {
		t.Fatalf("GetGoal = %+v, %v", got, err)
	}
	got.MatchType, got.MatchValue, got.Conditions, got.ValueMode = sites.MatchPathMatches, "/blog/*", nil, sites.ValueFixed
	if got, err = db.UpdateGoal(ctx, org.ID, got); err != nil || got.Conditions != nil || got.MatchType != sites.MatchPathMatches {
		t.Fatalf("UpdateGoal = %+v, %v", got, err)
	}
	plain, err := db.CreateGoal(ctx, org.ID, sites.Goal{SiteID: site.ID, Name: "Page", MatchType: sites.MatchPathEquals, MatchValue: "/"})
	if err != nil || plain.Conditions != nil || plain.ValueMode != sites.ValueFixed {
		t.Fatalf("plain goal = %+v, %v", plain, err)
	}

	m, err := db.CreateCalculatedMetric(ctx, sites.CalculatedMetric{OrgID: org.ID, Name: "Pro rate", Op: sites.CalcRatio,
		MetricA: "goal:1:conversions", MetricB: "visits", Format: sites.CalcPercent})
	if err != nil || m.ID == 0 || m.MetricID() == "" {
		t.Fatalf("CreateCalculatedMetric = %+v, %v", m, err)
	}
	if _, err := db.CreateCalculatedMetric(ctx, sites.CalculatedMetric{OrgID: org.ID, Name: "Pro rate", Op: sites.CalcRatio,
		MetricA: "visits", MetricB: "visits", Format: sites.CalcNumber}); !errors.Is(err, sites.ErrCalcExists) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := db.CreateCalculatedMetric(ctx, sites.CalculatedMetric{OrgID: other.ID, Name: "Pro rate", Op: sites.CalcDifference,
		MetricA: "visits", MetricB: "visitors", Format: sites.CalcNumber}); err != nil {
		t.Errorf("same name in another org: %v", err)
	}
	m.Format = sites.CalcNumber
	if m, err = db.UpdateCalculatedMetric(ctx, m); err != nil || m.Format != sites.CalcNumber {
		t.Fatalf("UpdateCalculatedMetric = %+v, %v", m, err)
	}
	if _, err := db.GetCalculatedMetric(ctx, other.ID, m.ID); !errors.Is(err, sites.ErrCalcNotFound) {
		t.Errorf("foreign get: %v", err)
	}
	// Row-level security: a request scoped to the other org sees none of this org's metrics.
	if list, err := db.ListCalculatedMetrics(authz.WithTenant(ctx, other.ID), org.ID); err != nil || len(list) != 0 {
		t.Errorf("cross-tenant list = %+v, %v", list, err)
	}
	list, err := db.ListCalculatedMetrics(ctx, org.ID)
	if err != nil || len(list) != 1 || list[0].Name != "Pro rate" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if err := db.DeleteCalculatedMetric(ctx, other.ID, m.ID); !errors.Is(err, sites.ErrCalcNotFound) {
		t.Errorf("foreign delete: %v", err)
	}
	if err := db.DeleteCalculatedMetric(ctx, org.ID, m.ID); err != nil {
		t.Fatal(err)
	}
}
