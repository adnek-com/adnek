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

func TestExperiments(t *testing.T) {
	vsites := fakeSites{
		1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 3, OrgID: 1, Kind: sites.KindGroup, Timezone: "UTC"}},
		2: {{ID: 2, OrgID: 2, Timezone: "UTC"}},
	}
	tokens := map[string]authz.Principal{
		"viewer": {Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: []authz.Permission{authz.StatsRead}},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}},
	}
	var got semantic.ExperimentsQuery
	var scope semantic.Scope
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: vsites, Version: "test", Catalog: semantic.DefaultCatalog(),
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
		Experiments: func(_ context.Context, s semantic.Scope, q semantic.ExperimentsQuery) (*semantic.ExperimentsResult, error) {
			got, scope = q, s
			if q.Experiment == "bad name" {
				return nil, semantic.ErrInvalidQuery
			}
			return &semantic.ExperimentsResult{GoalID: q.GoalID, Experiments: []semantic.Experiment{}}, nil
		},
	}))
	body := map[string]any{"from": "2026-11-01", "to": "2026-11-30", "goal_id": 7}
	if r := api.Post("/api/v1/sites/1/experiments", bearer("viewer"), body); r.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", r.Code, r.Body)
	}
	if got.Timezone != "Europe/Berlin" || got.GoalID != 7 || scope.OrgID != 1 || len(scope.SiteIDs) != 1 || scope.SiteIDs[0] != 1 {
		t.Errorf("engine got %+v in %+v", got, scope)
	}
	if r := api.Post("/api/v1/sites/1/experiments", bearer("viewer"), map[string]any{"from": "2026-11-01", "to": "2026-11-30",
		"goal_id": 7, "experiment": "bad name"}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("invalid query = %d, want 422", r.Code)
	}
	if r := api.Post("/api/v1/sites/3/experiments", bearer("viewer"), body); r.Code != http.StatusBadRequest {
		t.Errorf("group = %d, want 400", r.Code)
	}
	if r := api.Post("/api/v1/sites/2/experiments", bearer("viewer"), body); r.Code != http.StatusNotFound {
		t.Errorf("foreign site = %d, want 404", r.Code)
	}
}
