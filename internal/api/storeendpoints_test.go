package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeStoreEndpoints struct {
	eps map[string]sites.StoreEndpoint
}

func (f *fakeStoreEndpoints) ListStoreEndpoints(_ context.Context, _, siteID uint32) ([]sites.StoreEndpoint, error) {
	var out []sites.StoreEndpoint
	for _, e := range f.eps {
		if e.SiteID == siteID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeStoreEndpoints) PutStoreEndpoint(_ context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error) {
	f.eps[e.Store] = e
	return e, nil
}

func (f *fakeStoreEndpoints) UpdateStoreEndpoint(_ context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error) {
	if _, ok := f.eps[e.Store]; !ok {
		return e, sites.ErrStoreEndpointNotFound
	}
	f.eps[e.Store] = e
	return e, nil
}

func (f *fakeStoreEndpoints) DeleteStoreEndpoint(_ context.Context, _, _ uint32, store string) error {
	if _, ok := f.eps[store]; !ok {
		return sites.ErrStoreEndpointNotFound
	}
	delete(f.eps, store)
	return nil
}

func TestStoreEndpoints(t *testing.T) {
	st := &fakeStoreEndpoints{eps: map[string]sites.StoreEndpoint{}}
	log := &auditLog{}
	ss := fakeSites{1: {
		{ID: 1, OrgID: 1, Name: "Site A", Domain: "a.example", Timezone: "UTC", Currency: "EUR"},
		{ID: 4, OrgID: 1, Name: "Shop app", Domain: "com.example.shop", Timezone: "UTC", Currency: "EUR", Kind: sites.KindApp},
	}}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: ss, Auth: auth.New(testVerifier{}, nil), Version: "test",
		StoreEndpoints: st, BaseURL: "https://adnek.example/", Audit: &audit.Writer{Store: log}}))

	if resp := api.Put("/api/v1/sites/1/store-endpoints/apple", bearer("writer"), map[string]any{}); resp.Code != http.StatusUnprocessableEntity {
		t.Errorf("website: %d", resp.Code)
	}
	if resp := api.Put("/api/v1/sites/4/store-endpoints/apple", bearer("org1"), map[string]any{}); resp.Code != http.StatusForbidden {
		t.Errorf("without sites:manage: %d", resp.Code)
	}
	var out struct {
		Store   string `json:"store"`
		Enabled bool   `json:"enabled"`
		URL     string `json:"url"`
	}
	put := func(store string, body map[string]any, want int) {
		t.Helper()
		out.URL = ""
		resp := api.Put("/api/v1/sites/4/store-endpoints/"+store, bearer("writer"), body)
		if resp.Code != want {
			t.Fatalf("put %s %v: %d %s", store, body, resp.Code, resp.Body)
		}
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
	}
	put("apple", map[string]any{}, http.StatusOK)
	first := out.URL
	if !strings.HasPrefix(first, "https://adnek.example/api/v1/store/apple/") || len(first) < 60 || !out.Enabled {
		t.Errorf("created: %+v", out)
	}
	put("apple", map[string]any{"enabled": false}, http.StatusOK)
	if out.URL != "" || out.Enabled {
		t.Errorf("turned off: %+v (no URL expected)", out)
	}
	put("apple", map[string]any{"new_url": true}, http.StatusOK)
	if out.URL == "" || out.URL == first || out.Enabled {
		t.Errorf("new URL: %+v", out)
	}
	put("apple", map[string]any{"service_account": "push@x.iam.gserviceaccount.com"}, http.StatusUnprocessableEntity)
	put("google", map[string]any{"service_account": "not an address"}, http.StatusUnprocessableEntity)
	put("google", map[string]any{}, http.StatusUnprocessableEntity) // without it any Google token for the URL would pass
	put("google", map[string]any{"service_account": " Push@X.iam.gserviceaccount.com "}, http.StatusOK)
	if st.eps["google"].ServiceAccount != "push@x.iam.gserviceaccount.com" {
		t.Errorf("service account = %q", st.eps["google"].ServiceAccount)
	}
	resp := api.Get("/api/v1/sites/4/store-endpoints", bearer("writer"))
	if resp.Code != http.StatusOK || strings.Contains(resp.Body.String(), "hash") || strings.Contains(resp.Body.String(), "/api/v1/store/") {
		t.Errorf("list: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Delete("/api/v1/sites/4/store-endpoints/apple", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Errorf("delete: %d", resp.Code)
	}
	if resp := api.Delete("/api/v1/sites/4/store-endpoints/apple", bearer("writer")); resp.Code != http.StatusNotFound {
		t.Errorf("delete again: %d", resp.Code)
	}
	var actions []string
	for _, e := range log.evs {
		if strings.HasPrefix(e.Action, "site.") {
			actions = append(actions, e.Action)
		}
	}
	if want := "site.store_endpoint_created site.store_endpoint_updated site.store_endpoint_new_url site.store_endpoint_created site.store_endpoint_deleted"; strings.Join(actions, " ") != want {
		t.Errorf("audit = %v", actions)
	}
}
