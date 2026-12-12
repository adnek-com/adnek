package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeGoals is an in-memory GoalStore with the store's scoping and validation rules.
type fakeGoals struct {
	goals []sites.Goal
	next  int64
}

func (f *fakeGoals) ListGoalsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Goal, error) {
	out := []sites.Goal{}
	for _, g := range f.goals {
		if g.OrgID == orgID && g.SiteID == siteID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (f *fakeGoals) GetGoal(_ context.Context, orgID, siteID uint32, id int64) (sites.Goal, error) {
	i := f.find(orgID, siteID, id)
	if i < 0 {
		return sites.Goal{}, sites.ErrGoalNotFound
	}
	return f.goals[i], nil
}

func (f *fakeGoals) CreateGoal(_ context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	if err := g.Validate(); err != nil {
		return sites.Goal{}, err
	}
	if f.dup(g) {
		return sites.Goal{}, sites.ErrGoalExists
	}
	f.next++
	g.ID, g.OrgID = f.next, orgID
	f.goals = append(f.goals, g)
	return g, nil
}

func (f *fakeGoals) UpdateGoal(_ context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	if err := g.Validate(); err != nil {
		return sites.Goal{}, err
	}
	i := f.find(orgID, g.SiteID, g.ID)
	if i < 0 {
		return sites.Goal{}, sites.ErrGoalNotFound
	}
	if f.dup(g) {
		return sites.Goal{}, sites.ErrGoalExists
	}
	f.goals[i] = g
	return g, nil
}

func (f *fakeGoals) DeleteGoal(_ context.Context, orgID, siteID uint32, id int64) error {
	i := f.find(orgID, siteID, id)
	if i < 0 {
		return sites.ErrGoalNotFound
	}
	f.goals = slices.Delete(f.goals, i, i+1)
	return nil
}

func (f *fakeGoals) find(orgID, siteID uint32, id int64) int {
	return slices.IndexFunc(f.goals, func(g sites.Goal) bool { return g.OrgID == orgID && g.SiteID == siteID && g.ID == id })
}

func (f *fakeGoals) dup(g sites.Goal) bool {
	return slices.ContainsFunc(f.goals, func(x sites.Goal) bool { return x.SiteID == g.SiteID && x.Name == g.Name && x.ID != g.ID })
}

func TestGoals(t *testing.T) {
	store := &fakeGoals{goals: []sites.Goal{{ID: 100, OrgID: 2, SiteID: 2, Name: "Foreign", MatchType: sites.MatchEventName, MatchValue: "x"}}, next: 100}
	var changed []uint32
	o := Options{Goals: store, GoalsChanged: func(org uint32) { changed = append(changed, org) }}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	resp := api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": " Signup ", "match_type": "path_equals", "match_value": "/signup", "value": 12.5})
	if resp.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	var g sites.Goal
	if err := json.Unmarshal(resp.Body.Bytes(), &g); err != nil || g.ID != 101 || g.Name != "Signup" || g.SiteID != 1 || g.Value == nil || *g.Value != 12.5 {
		t.Fatalf("created = %s (%v)", resp.Body, err)
	}
	if strings.Contains(resp.Body.String(), "org_id") {
		t.Error("goal exposes org_id")
	}

	for name, tc := range map[string]struct {
		do   func() *http.Response
		want int
	}{
		"read token cannot create": {func() *http.Response {
			return api.Post("/api/v1/sites/1/goals", bearer("org1"), map[string]any{"name": "a", "match_type": "event_name", "match_value": "a"}).Result()
		}, http.StatusForbidden},
		"duplicate name": {func() *http.Response {
			return api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": "Signup", "match_type": "event_name", "match_value": "a"}).Result()
		}, http.StatusConflict},
		"path without slash": {func() *http.Response {
			return api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": "b", "match_type": "path_contains", "match_value": "pricing"}).Result()
		}, http.StatusUnprocessableEntity},
		"unknown match type": {func() *http.Response {
			return api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": "b", "match_type": "regex", "match_value": "/a"}).Result()
		}, http.StatusUnprocessableEntity},
		"foreign site": {func() *http.Response {
			return api.Post("/api/v1/sites/2/goals", bearer("writer"), map[string]any{"name": "b", "match_type": "event_name", "match_value": "a"}).Result()
		}, http.StatusNotFound},
		"foreign goal": {func() *http.Response {
			return api.Patch("/api/v1/sites/2/goals/100", bearer("writer"), map[string]any{"archived": true}).Result()
		}, http.StatusNotFound},
		"goal of another site": {func() *http.Response {
			return api.Patch("/api/v1/sites/3/goals/101", bearer("writer"), map[string]any{"archived": true}).Result()
		}, http.StatusNotFound},
		"foreign site list": {func() *http.Response { return api.Get("/api/v1/sites/2/goals", bearer("org1")).Result() }, http.StatusNotFound},
		"list needs read scope": {func() *http.Response {
			return api.Get("/api/v1/sites/1/goals", bearer("ingest")).Result()
		}, http.StatusForbidden},
		"delete unknown": {func() *http.Response { return api.Delete("/api/v1/sites/1/goals/999", bearer("writer")).Result() }, http.StatusNotFound},
	} {
		if got := tc.do().StatusCode; got != tc.want {
			t.Errorf("%s: status = %d, want %d", name, got, tc.want)
		}
	}

	resp = api.Patch("/api/v1/sites/1/goals/101", bearer("writer"), map[string]any{"archived": true, "value": 0})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"archived":true`) || !strings.Contains(resp.Body.String(), `"value":null`) ||
		!strings.Contains(resp.Body.String(), `"match_value":"/signup"`) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	resp = api.Get("/api/v1/sites/1/goals", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"name":"Signup"`) || strings.Contains(resp.Body.String(), "Foreign") {
		t.Fatalf("list: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/sites/3/goals", bearer("org1")); strings.TrimSpace(resp.Body.String()) != `{"goals":[]}` {
		t.Errorf("empty list = %s", resp.Body)
	}
	if resp := api.Delete("/api/v1/sites/1/goals/101", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.Code, resp.Body)
	}
	if !slices.Equal(changed, []uint32{1, 1, 1}) {
		t.Errorf("GoalsChanged calls = %v, want one per successful write", changed)
	}

	if resp := newTestAPIWith(t, Options{}).Get("/api/v1/sites/1/goals", bearer("org1")); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("without a goal store: status = %d, want 503", resp.Code)
	}
}
