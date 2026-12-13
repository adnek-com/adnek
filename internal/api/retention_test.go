package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeCrossSite struct{ v sites.CrossSiteVisitors }

func (f fakeCrossSite) OrgCrossSite(context.Context, uint32) (sites.OrgCrossSite, error) {
	return sites.OrgCrossSite{CrossSiteVisitors: f.v}, nil
}

func (f fakeCrossSite) SetOrgCrossSite(context.Context, uint32, sites.CrossSiteVisitors, bool, int64) (sites.OrgCrossSite, error) {
	return sites.OrgCrossSite{}, nil
}

func (f fakeCrossSite) CrossSiteHosts(context.Context, uint32) ([]string, error) { return nil, nil }

func TestRetention(t *testing.T) {
	vsites := fakeSites{
		1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin", VisitorLogEnabled: true}},
		2: {{ID: 2, OrgID: 2, Timezone: "UTC"}},
	}
	tokens := map[string]authz.Principal{
		"viewer": {Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: []authz.Permission{authz.StatsRead}},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}},
	}
	var got semantic.RetentionQuery
	var scope semantic.Scope
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: vsites, Version: "test",
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
		Retention: func(_ context.Context, s semantic.Scope, q semantic.RetentionQuery) (*semantic.RetentionResult, error) {
			got, scope = q, s
			if q.Granularity == "year" {
				return nil, semantic.ErrInvalidQuery
			}
			return &semantic.RetentionResult{By: q.By, Cohorts: []semantic.RetentionCohort{}, Average: []semantic.RetentionCell{}}, nil
		},
	}))
	body := map[string]any{"from": "2026-11-01", "to": "2026-11-30", "by": "user", "entry": map[string]any{"type": "event_name", "value": "workout"}}
	if r := api.Post("/api/v1/sites/1/retention", bearer("viewer"), body); r.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", r.Code, r.Body)
	}
	if got.Timezone != "Europe/Berlin" || got.By != "user" || got.Entry.Value != "workout" || got.PerSite || scope.OrgID != 1 || len(scope.SiteIDs) != 1 {
		t.Errorf("engine got %+v in %+v", got, scope)
	}
	if r := api.Post("/api/v1/sites/2/retention", bearer("viewer"), body); r.Code != http.StatusNotFound {
		t.Errorf("foreign site = %d, want 404", r.Code)
	}
}

func TestRetentionPerSite(t *testing.T) {
	group := sites.Site{ID: 9, OrgID: 1, Kind: sites.KindGroup}
	for _, tc := range []struct {
		v      *sites.CrossSiteVisitors
		s      sites.Site
		by     string
		perSit bool
	}{
		{nil, sites.Site{ID: 1, OrgID: 1}, semantic.RetentionByVisitor, false}, // one website: nothing to join
		{nil, group, semantic.RetentionByVisitor, true},                        // no setting: the stricter count
		{&sites.CrossSiteVisitors{Consented: true}, group, semantic.RetentionByVisitor, false},
		{&sites.CrossSiteVisitors{Consented: true}, group, semantic.RetentionByUser, true},
		{&sites.CrossSiteVisitors{Cookieless: true}, group, semantic.RetentionByVisitor, true}, // cookieless ids are never counted
		{&sites.CrossSiteVisitors{UserIDs: true}, group, semantic.RetentionByUser, false},
	} {
		h := &handlers{}
		if tc.v != nil {
			h.o.CrossSite = fakeCrossSite{*tc.v}
		}
		if got := h.retentionPerSite(t.Context(), tc.s, tc.by); got != tc.perSit {
			t.Errorf("%+v %s: perSite = %v, want %v", tc.v, tc.by, got, tc.perSit)
		}
	}
}
