package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeFunnels is an in-memory FunnelStore with the store's scoping and validation rules.
type fakeFunnels struct {
	funnels []sites.Funnel
	next    int64
}

func (f *fakeFunnels) ListFunnelsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Funnel, error) {
	out := []sites.Funnel{}
	for _, x := range f.funnels {
		if x.OrgID == orgID && x.SiteID == siteID {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f *fakeFunnels) GetFunnel(_ context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error) {
	i := f.find(orgID, siteID, id)
	if i < 0 {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	return f.funnels[i], nil
}

func (f *fakeFunnels) CreateFunnel(_ context.Context, x sites.Funnel) (sites.Funnel, error) {
	if err := x.Validate(); err != nil {
		return sites.Funnel{}, err
	}
	if f.dup(x) {
		return sites.Funnel{}, sites.ErrFunnelExists
	}
	f.next++
	x.ID = f.next
	f.funnels = append(f.funnels, x)
	return x, nil
}

func (f *fakeFunnels) UpdateFunnel(_ context.Context, x sites.Funnel) (sites.Funnel, error) {
	if err := x.Validate(); err != nil {
		return sites.Funnel{}, err
	}
	i := f.find(x.OrgID, x.SiteID, x.ID)
	if i < 0 {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	if f.dup(x) {
		return sites.Funnel{}, sites.ErrFunnelExists
	}
	f.funnels[i] = x
	return x, nil
}

func (f *fakeFunnels) DeleteFunnel(_ context.Context, orgID, siteID uint32, id int64) error {
	i := f.find(orgID, siteID, id)
	if i < 0 {
		return sites.ErrFunnelNotFound
	}
	f.funnels = slices.Delete(f.funnels, i, i+1)
	return nil
}

func (f *fakeFunnels) find(orgID, siteID uint32, id int64) int {
	return slices.IndexFunc(f.funnels, func(x sites.Funnel) bool { return x.OrgID == orgID && x.SiteID == siteID && x.ID == id })
}

func (f *fakeFunnels) dup(x sites.Funnel) bool {
	return slices.ContainsFunc(f.funnels, func(y sites.Funnel) bool { return y.SiteID == x.SiteID && y.Name == x.Name && y.ID != x.ID })
}

func TestFunnels(t *testing.T) {
	two := []sites.FunnelStep{{Type: "path_equals", Value: "/"}, {Type: "path_equals", Value: "/x"}}
	store := &fakeFunnels{funnels: []sites.Funnel{{ID: 100, OrgID: 2, SiteID: 2, Name: "Foreign", FunnelDefinition: sites.FunnelDefinition{Steps: two}}}, next: 100}
	goals := &fakeGoals{goals: []sites.Goal{{ID: 7, OrgID: 1, SiteID: 1, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "signup"}}}
	var runs []semantic.Scope
	var lastDef sites.FunnelDefinition
	var lastRun semantic.FunnelRun
	o := Options{Funnels: store, Goals: goals, RunFunnel: func(_ context.Context, s semantic.Scope, siteID uint32, d sites.FunnelDefinition, q semantic.FunnelRun) (*semantic.FunnelResult, error) {
		runs, lastDef, lastRun = append(runs, s), d, q
		if q.Breakdown == "bad" {
			return nil, semantic.ErrInvalidQuery
		}
		return &semantic.FunnelResult{Unit: "visits", FunnelFigures: semantic.FunnelFigures{From: q.From, To: q.To, Total: 3, Steps: []semantic.FunnelStepResult{}}}, nil
	}}
	var batchDefs int
	o.RunFunnels = func(_ context.Context, s semantic.Scope, _ uint32, defs []sites.FunnelDefinition, _ semantic.FunnelBatchRun) ([]semantic.FunnelHeadline, error) {
		batchDefs = len(defs)
		out := make([]semantic.FunnelHeadline, len(defs))
		for i, d := range defs {
			out[i] = semantic.FunnelHeadline{Unit: "visits", Entered: uint64(len(d.Steps))}
		}
		return out, nil
	}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	body := map[string]any{"name": " Signup path ", "steps": []map[string]any{
		{"type": "path_equals", "value": "/", "label": "Home"}, {"type": "goal_id", "value": "7"},
	}, "window_seconds": 1800}
	resp := api.Post("/api/v1/sites/1/funnels", bearer("writer"), body)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	var f sites.Funnel
	if err := json.Unmarshal(resp.Body.Bytes(), &f); err != nil || f.ID != 101 || f.Name != "Signup path" || f.Mode != "same_visit" || f.WindowSeconds != 1800 || len(f.Steps) != 2 {
		t.Fatalf("created = %s (%v)", resp.Body, err)
	}
	if strings.Contains(resp.Body.String(), "org_id") {
		t.Error("funnel exposes org_id")
	}

	steps := func(v ...string) []map[string]any {
		out := []map[string]any{}
		for _, s := range v {
			typ, val, _ := strings.Cut(s, " ")
			out = append(out, map[string]any{"type": typ, "value": val})
		}
		return out
	}
	for name, tc := range map[string]struct {
		do   func() *http.Response
		want int
	}{
		"read token cannot create": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("org1"), map[string]any{"name": "a", "steps": steps("path_equals /", "path_equals /a")}).Result()
		}, http.StatusForbidden},
		"duplicate name": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("writer"), map[string]any{"name": "Signup path", "steps": steps("path_equals /", "path_equals /a")}).Result()
		}, http.StatusConflict},
		"one step": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("writer"), map[string]any{"name": "b", "steps": steps("path_equals /")}).Result()
		}, http.StatusUnprocessableEntity},
		"path without slash": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("writer"), map[string]any{"name": "b", "steps": steps("path_equals /", "path_equals x")}).Result()
		}, http.StatusUnprocessableEntity},
		"unknown goal": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("writer"), map[string]any{"name": "b", "steps": steps("path_equals /", "goal_id 8")}).Result()
		}, http.StatusUnprocessableEntity},
		"across visits without window": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels", bearer("writer"), map[string]any{"name": "b", "mode": "across_visits", "steps": steps("path_equals /", "path_equals /a")}).Result()
		}, http.StatusUnprocessableEntity},
		"foreign site": {func() *http.Response {
			return api.Post("/api/v1/sites/2/funnels", bearer("writer"), map[string]any{"name": "b", "steps": steps("path_equals /", "path_equals /a")}).Result()
		}, http.StatusNotFound},
		"foreign funnel": {func() *http.Response {
			return api.Patch("/api/v1/sites/2/funnels/100", bearer("writer"), map[string]any{"archived": true}).Result()
		}, http.StatusNotFound},
		"funnel of another site": {func() *http.Response {
			return api.Patch("/api/v1/sites/3/funnels/101", bearer("writer"), map[string]any{"archived": true}).Result()
		}, http.StatusNotFound},
		"run foreign funnel": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels/100/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31"}).Result()
		}, http.StatusNotFound},
		"run on foreign site": {func() *http.Response {
			return api.Post("/api/v1/sites/2/funnels/100/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31"}).Result()
		}, http.StatusNotFound},
		"preview on foreign site": {func() *http.Response {
			return api.Post("/api/v1/sites/2/funnels/preview", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31", "steps": steps("path_equals /", "path_equals /a")}).Result()
		}, http.StatusNotFound},
		"invalid run": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels/101/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31", "breakdown": "bad"}).Result()
		}, http.StatusBadRequest},
		"list needs read scope": {func() *http.Response { return api.Get("/api/v1/sites/1/funnels", bearer("ingest")).Result() }, http.StatusForbidden},
		"run needs read scope": {func() *http.Response {
			return api.Post("/api/v1/sites/1/funnels/101/run", bearer("ingest"), map[string]any{"from": "2026-01-01", "to": "2026-01-31"}).Result()
		}, http.StatusForbidden},
		"delete unknown": {func() *http.Response { return api.Delete("/api/v1/sites/1/funnels/999", bearer("writer")).Result() }, http.StatusNotFound},
	} {
		if got := tc.do().StatusCode; got != tc.want {
			t.Errorf("%s: status = %d, want %d", name, got, tc.want)
		}
	}

	resp = api.Post("/api/v1/sites/1/funnels/101/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31",
		"breakdown": "channel", "compare": map[string]any{"from": "2025-12-01", "to": "2025-12-31"}})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"total":3`) {
		t.Fatalf("run: %d %s", resp.Code, resp.Body)
	}
	if n := len(runs); n == 0 || runs[n-1].OrgID != 1 || !slices.Equal(runs[n-1].SiteIDs, []uint32{1}) || lastDef.WindowSeconds != 1800 ||
		lastRun.Timezone == "" || lastRun.Compare == nil || lastRun.Breakdown != "channel" {
		t.Errorf("run got scope %+v def %+v q %+v", runs, lastDef, lastRun)
	}
	resp = api.Post("/api/v1/sites/1/funnels/preview", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31",
		"steps": steps("path_equals /", "event_name signup"), "strict_order": true})
	if resp.Code != http.StatusOK || !lastDef.StrictOrder || len(lastDef.Steps) != 2 {
		t.Fatalf("preview: %d %s (%+v)", resp.Code, resp.Body, lastDef)
	}

	// Batch: 51 more funnels on site 1 -> two pages; ids pick funnels in order and skip unknown/foreign ones.
	for i := range 51 {
		store.funnels = append(store.funnels, sites.Funnel{ID: int64(200 + i), OrgID: 1, SiteID: 1, Name: fmt.Sprint("f", i), FunnelDefinition: sites.FunnelDefinition{Steps: two}})
	}
	period := map[string]any{"from": "2026-01-01", "to": "2026-01-31"}
	resp = api.Post("/api/v1/sites/1/funnels/run", bearer("org1"), period)
	if resp.Code != http.StatusOK || batchDefs != 50 || !strings.Contains(resp.Body.String(), `"next_offset":50`) {
		t.Fatalf("batch page 1: %d %s (%d defs)", resp.Code, resp.Body, batchDefs)
	}
	resp = api.Post("/api/v1/sites/1/funnels/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31", "offset": 50})
	if resp.Code != http.StatusOK || batchDefs != 2 || !strings.Contains(resp.Body.String(), `"next_offset":null`) {
		t.Fatalf("batch page 2: %d %s", resp.Code, resp.Body)
	}
	resp = api.Post("/api/v1/sites/1/funnels/run", bearer("org1"), map[string]any{"from": "2026-01-01", "to": "2026-01-31", "ids": []int{201, 100, 101}})
	if resp.Code != http.StatusOK || batchDefs != 2 || !strings.Contains(resp.Body.String(), `"funnels":[{"id":201,`) || strings.Contains(resp.Body.String(), `"id":100`) {
		t.Fatalf("batch ids: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites/2/funnels/run", bearer("org1"), period); resp.Code != http.StatusNotFound {
		t.Errorf("batch on a foreign site: %d", resp.Code)
	}
	store.funnels = store.funnels[:len(store.funnels)-51]

	resp = api.Patch("/api/v1/sites/1/funnels/101", bearer("writer"), map[string]any{"archived": true, "steps": steps("path_equals /", "path_equals /a", "event_name x")})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"archived":true`) || !strings.Contains(resp.Body.String(), `"window_seconds":1800`) ||
		!strings.Contains(resp.Body.String(), `"event_name"`) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	resp = api.Get("/api/v1/sites/1/funnels", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"name":"Signup path"`) || strings.Contains(resp.Body.String(), "Foreign") {
		t.Fatalf("list: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/sites/1/funnels/101", bearer("org1")); resp.Code != http.StatusOK {
		t.Errorf("get: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/sites/3/funnels", bearer("org1")); strings.TrimSpace(resp.Body.String()) != `{"funnels":[]}` {
		t.Errorf("empty list = %s", resp.Body)
	}
	if resp := api.Delete("/api/v1/sites/1/funnels/101", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.Code, resp.Body)
	}
	if resp := newTestAPIWith(t, Options{}).Get("/api/v1/sites/1/funnels", bearer("org1")); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("without a funnel store: status = %d, want 503", resp.Code)
	}
}
