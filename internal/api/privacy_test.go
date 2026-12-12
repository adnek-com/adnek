package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakePrivacy stores settings per site id; sites of testSites are scoped by their org.
type fakePrivacy map[uint32]sites.Privacy

func (f fakePrivacy) owned(orgID, siteID uint32) bool {
	return slices.ContainsFunc(testSites[orgID], func(s sites.Site) bool { return s.ID == siteID })
}

func (f fakePrivacy) GetPrivacy(_ context.Context, orgID, siteID uint32) (sites.Privacy, error) {
	if !f.owned(orgID, siteID) {
		return sites.Privacy{}, sites.ErrSiteNotFound
	}
	if p, ok := f[siteID]; ok {
		return p, nil
	}
	return sites.DefaultPrivacy(), nil
}

func (f fakePrivacy) UpdatePrivacy(_ context.Context, orgID, siteID uint32, p sites.Privacy) (sites.Privacy, error) {
	if !f.owned(orgID, siteID) {
		return sites.Privacy{}, sites.ErrSiteNotFound
	}
	if err := p.Validate(); err != nil {
		return sites.Privacy{}, err
	}
	f[siteID] = p
	return p, nil
}

func TestPrivacy(t *testing.T) {
	store := fakePrivacy{}
	refreshed := 0
	o := Options{Privacy: store, SitesChanged: func() { refreshed++ }}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	resp := api.Get("/api/v1/sites/1/privacy", bearer("org1"))
	var got Privacy
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got) != nil ||
		got.RetentionMonths != 25 || !got.RespectDNT || len(got.DefaultExcludedQueryParams) == 0 || got.ExcludedIPs == nil {
		t.Fatalf("get: %d %s", resp.Code, resp.Body)
	}

	resp = api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{
		"retention_months": 13, "excluded_ips": []string{"10.1.2.3/8", "203.0.113.7"}, "excluded_query_params": []string{"Gclid"},
	})
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got) != nil {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	if got.RetentionMonths != 13 || !got.RespectDNT || !slices.Equal(got.ExcludedIPs, []string{"10.0.0.0/8", "203.0.113.7/32"}) ||
		!slices.Equal(got.ExcludedQueryParams, []string{"gclid"}) {
		t.Errorf("patched = %+v", got)
	}
	if refreshed != 1 {
		t.Errorf("site registry refreshed %d times after a privacy change, want 1 (e2e D4)", refreshed)
	}

	for name, tc := range map[string]struct {
		do   func() int
		want int
	}{
		"read token cannot write": {func() int {
			return api.Patch("/api/v1/sites/1/privacy", bearer("org1"), map[string]any{"respect_dnt": false}).Code
		}, http.StatusForbidden},
		"foreign site get": {func() int { return api.Get("/api/v1/sites/2/privacy", bearer("org1")).Code }, http.StatusNotFound},
		"foreign site patch": {func() int {
			return api.Patch("/api/v1/sites/2/privacy", bearer("writer"), map[string]any{"respect_dnt": false}).Code
		}, http.StatusNotFound},
		"bad retention": {func() int {
			return api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"retention_months": 12}).Code
		}, http.StatusUnprocessableEntity},
		"bad ip": {func() int {
			return api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"excluded_ips": []string{"nope"}}).Code
		}, http.StatusUnprocessableEntity},
		"utm param": {func() int {
			return api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"excluded_query_params": []string{"utm_source"}}).Code
		}, http.StatusUnprocessableEntity},
		"needs read scope": {func() int { return api.Get("/api/v1/sites/1/privacy", bearer("ingest")).Code }, http.StatusForbidden},
	} {
		if got := tc.do(); got != tc.want {
			t.Errorf("%s: status %d, want %d", name, got, tc.want)
		}
	}
	if store[1].RetentionMonths != 13 {
		t.Error("failed requests changed the stored settings")
	}
	if refreshed != 1 {
		t.Errorf("failed requests refreshed the site registry (%d)", refreshed)
	}
}
