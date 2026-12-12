package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeTracking is an in-memory TrackingStore with the store's scoping and validation rules.
type fakeTracking struct {
	dims   []sites.CustomDimension
	next   int64
	params map[uint32][]string
}

func (f *fakeTracking) ListCustomDimensions(_ context.Context, orgID, siteID uint32) ([]sites.CustomDimension, error) {
	return slices.DeleteFunc(slices.Clone(f.dims), func(d sites.CustomDimension) bool { return d.OrgID != orgID || d.SiteID != siteID }), nil
}

func (f *fakeTracking) find(orgID, siteID uint32, id int64) int {
	return slices.IndexFunc(f.dims, func(d sites.CustomDimension) bool { return d.OrgID == orgID && d.SiteID == siteID && d.ID == id })
}

func (f *fakeTracking) GetCustomDimension(_ context.Context, orgID, siteID uint32, id int64) (sites.CustomDimension, error) {
	if i := f.find(orgID, siteID, id); i >= 0 {
		return f.dims[i], nil
	}
	return sites.CustomDimension{}, sites.ErrDimensionNotFound
}

func (f *fakeTracking) CreateCustomDimension(_ context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	if err := d.Validate(); err != nil {
		return d, err
	}
	if slices.ContainsFunc(f.dims, func(x sites.CustomDimension) bool { return x.SiteID == d.SiteID && x.Key == d.Key }) {
		return d, sites.ErrDimensionExists
	}
	f.next++
	d.ID, d.OrgID = f.next, orgID
	f.dims = append(f.dims, d)
	return d, nil
}

func (f *fakeTracking) UpdateCustomDimension(_ context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	if err := d.Validate(); err != nil {
		return d, err
	}
	i := f.find(orgID, d.SiteID, d.ID)
	if i < 0 {
		return d, sites.ErrDimensionNotFound
	}
	f.dims[i] = d
	return d, nil
}

func (f *fakeTracking) DeleteCustomDimension(_ context.Context, orgID, siteID uint32, id int64) error {
	i := f.find(orgID, siteID, id)
	if i < 0 {
		return sites.ErrDimensionNotFound
	}
	f.dims = slices.Delete(f.dims, i, i+1)
	return nil
}

func (f *fakeTracking) GetSearchParams(_ context.Context, _, siteID uint32) ([]string, error) {
	return f.params[siteID], nil
}

func (f *fakeTracking) UpdateSearchParams(_ context.Context, _, siteID uint32, p []string) ([]string, error) {
	p, err := sites.NormalizeSearchParams(p)
	if err == nil {
		f.params[siteID] = p
	}
	return p, err
}

func TestTrackingAPI(t *testing.T) {
	store := &fakeTracking{params: map[uint32][]string{1: sites.DefaultSearchParams}}
	refreshed := 0
	o := Options{Tracking: store, SitesChanged: func() { refreshed++ }}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	resp := api.Post("/api/v1/sites/1/custom-dimensions", bearer("writer"), map[string]any{"name": " Plan ", "key": "plan", "scope": "visit"})
	if resp.Code != http.StatusCreated || !strings.Contains(resp.Body.String(), `"dimension":"visit_props.plan"`) ||
		!strings.Contains(resp.Body.String(), `"active":true`) || !strings.Contains(resp.Body.String(), `"name":"Plan"`) {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	for name, tc := range map[string]struct {
		code int
		got  int
	}{
		"read token cannot create": {http.StatusForbidden, api.Post("/api/v1/sites/1/custom-dimensions", bearer("org1"),
			map[string]any{"name": "a", "key": "a", "scope": "action"}).Code},
		"duplicate key": {http.StatusConflict, api.Post("/api/v1/sites/1/custom-dimensions", bearer("writer"),
			map[string]any{"name": "Plan 2", "key": "plan", "scope": "action"}).Code},
		"bad scope": {http.StatusUnprocessableEntity, api.Post("/api/v1/sites/1/custom-dimensions", bearer("writer"),
			map[string]any{"name": "x", "key": "x", "scope": "page"}).Code},
		"bad key": {http.StatusUnprocessableEntity, api.Post("/api/v1/sites/1/custom-dimensions", bearer("writer"),
			map[string]any{"name": "x", "key": "a b", "scope": "action"}).Code},
		"foreign site": {http.StatusNotFound, api.Get("/api/v1/sites/2/custom-dimensions", bearer("org1")).Code},
		"unknown dimension": {http.StatusNotFound, api.Patch("/api/v1/sites/1/custom-dimensions/99", bearer("writer"),
			map[string]any{"active": false}).Code},
		"bad search param": {http.StatusUnprocessableEntity, api.Put("/api/v1/sites/1/site-search", bearer("writer"),
			map[string]any{"params": []string{"a=b"}}).Code},
		"read token cannot set search params": {http.StatusForbidden, api.Put("/api/v1/sites/1/site-search", bearer("org1"),
			map[string]any{"params": []string{"q"}}).Code},
	} {
		if tc.got != tc.code {
			t.Errorf("%s: status %d, want %d", name, tc.got, tc.code)
		}
	}
	resp = api.Patch("/api/v1/sites/1/custom-dimensions/1", bearer("writer"), map[string]any{"scope": "action", "active": false})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"dimension":"props.plan"`) || !strings.Contains(resp.Body.String(), `"active":false`) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/sites/1/custom-dimensions", bearer("org1")); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"key":"plan"`) {
		t.Fatalf("list: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Delete("/api/v1/sites/1/custom-dimensions/1", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.Code)
	}

	resp = api.Put("/api/v1/sites/1/site-search", bearer("writer"), map[string]any{"params": []string{" Q ", "q", "term"}})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"params":["q","term"]`) || refreshed != 1 {
		t.Fatalf("site search: %d %s (refreshed %d)", resp.Code, resp.Body, refreshed)
	}
	if resp := api.Get("/api/v1/sites/1/site-search", bearer("org1")); !strings.Contains(resp.Body.String(), `"default_params":["q","query","s","search","keyword"]`) {
		t.Errorf("get site search: %s", resp.Body)
	}
	if resp := newTestAPIWith(t, Options{}).Get("/api/v1/sites/1/custom-dimensions", bearer("org1")); resp.Code != http.StatusServiceUnavailable {
		t.Errorf("without a store: status %d, want 503", resp.Code)
	}
}
