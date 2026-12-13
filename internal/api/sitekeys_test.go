package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeKeys struct {
	keys    []sites.Key
	changed int
}

func (f *fakeKeys) ListSiteKeys(_ context.Context, orgID, siteID uint32) ([]sites.Key, error) {
	var out []sites.Key
	for _, k := range f.keys {
		if k.OrgID == orgID && k.SiteID == siteID {
			out = append(out, k)
		}
	}
	return out, nil
}

func (f *fakeKeys) CreateSiteKey(_ context.Context, k sites.Key) (sites.Key, error) {
	k.ID = int64(len(f.keys) + 1)
	f.keys = append(f.keys, k)
	return k, nil
}

func (f *fakeKeys) UpdateSiteKey(_ context.Context, k sites.Key) (sites.Key, error) {
	for i := range f.keys {
		if f.keys[i].ID == k.ID {
			f.keys[i] = k
			return k, nil
		}
	}
	return sites.Key{}, sites.ErrKeyNotFound
}

func (f *fakeKeys) RevokeSiteKey(_ context.Context, orgID, siteID uint32, id int64) error {
	for i := range f.keys {
		if k := &f.keys[i]; k.ID == id && k.OrgID == orgID && k.SiteID == siteID && k.RevokedAt == nil {
			now := k.CreatedAt
			k.RevokedAt = &now
			return nil
		}
	}
	return sites.ErrKeyNotFound
}

func TestSiteKeys(t *testing.T) {
	store := &fakeKeys{}
	api := newTestAPIWith(t, Options{SiteKeys: store, SitesChanged: func() { store.changed++ }})

	if resp := api.Post("/api/v1/sites/1/keys", bearer("org1"), map[string]any{"name": "Web"}); resp.Code != http.StatusForbidden {
		t.Errorf("create without sites:manage: %d", resp.Code)
	}
	if resp := api.Post("/api/v1/sites/2/keys", bearer("writer"), map[string]any{"name": "Web"}); resp.Code != http.StatusNotFound {
		t.Errorf("create in another org: %d", resp.Code)
	}
	if resp := api.Post("/api/v1/sites/1/keys", bearer("writer"), map[string]any{"name": "Web", "allowed_origins": []string{"example.com"}}); resp.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad origin: %d %s", resp.Code, resp.Body)
	}
	resp := api.Post("/api/v1/sites/1/keys", bearer("writer"), map[string]any{"name": " Web ", "allowed_origins": []string{"https://A.example/"}})
	if resp.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	var created struct {
		ID             int64    `json:"id"`
		Key            string   `json:"key"`
		Last4          string   `json:"last4"`
		Name           string   `json:"name"`
		AllowedOrigins []string `json:"allowed_origins"`
	}
	_ = json.Unmarshal(resp.Body.Bytes(), &created)
	if p, ok := iam.ParseToken(created.Key); !ok || p != iam.PrefixPublishable || created.Last4 != created.Key[50:] ||
		created.Name != "Web" || !slices.Equal(created.AllowedOrigins, []string{"https://a.example"}) {
		t.Errorf("created %+v", created)
	}
	if k := store.keys[0]; k.Hash != iam.HashToken(created.Key) || k.OrgID != 1 || k.SiteID != 1 {
		t.Errorf("stored %+v", k)
	}
	if strings.Contains(resp.Body.String(), store.keys[0].Hash) {
		t.Error("hash in the response")
	}

	resp = api.Get("/api/v1/sites/1/keys", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"last4"`) || strings.Contains(resp.Body.String(), created.Key) {
		t.Errorf("list: %d %s", resp.Code, resp.Body)
	}

	resp = api.Patch("/api/v1/sites/1/keys/1", bearer("writer"), map[string]any{"allowed_origins": []string{}})
	if resp.Code != http.StatusOK || len(store.keys[0].AllowedOrigins) != 0 || store.keys[0].Name != "Web" {
		t.Errorf("update: %d %s %+v", resp.Code, resp.Body, store.keys[0])
	}
	if resp := api.Delete("/api/v1/sites/1/keys/1", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Errorf("revoke: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Delete("/api/v1/sites/1/keys/1", bearer("writer")); resp.Code != http.StatusNotFound {
		t.Errorf("revoke twice: %d", resp.Code)
	}
	if resp := api.Patch("/api/v1/sites/1/keys/1", bearer("writer"), map[string]any{"name": "x"}); resp.Code != http.StatusNotFound {
		t.Errorf("update a revoked key: %d", resp.Code)
	}
	if store.changed != 3 {
		t.Errorf("registry refreshed %d times, want 3", store.changed)
	}
}

// TestIngestOperationDocumented: every event type is in the ingest operation's schema and in the server-side docs
// (review T-12), and the operation offers token, key and no credential.
func TestIngestOperationDocumented(t *testing.T) {
	spec, err := OpenAPISpec("test")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Security []map[string][]string `json:"security"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Additional any `json:"additionalProperties"`
				Properties map[string]struct {
					Enum []any `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}
	op, ok := doc.Paths[ingestPath]["post"]
	if !ok || len(op.Security) != 3 {
		t.Fatalf("ingest operation %+v", op)
	}
	// The collector ignores unknown fields; additive fields must not break strict generated clients.
	if a := doc.Components.Schemas["WireEvent"].Additional; a != true {
		t.Errorf("WireEvent additionalProperties = %v, want true", a)
	}
	enum := doc.Components.Schemas["WireEvent"].Properties["type"].Enum
	md, err := os.ReadFile("../../docs/tracking/server-side.md")
	if err != nil {
		t.Fatal(err)
	}
	for typ := range event.ValidTypes {
		if !slices.Contains(enum, any(typ)) {
			t.Errorf("type %s missing from the WireEvent schema", typ)
		}
		if !strings.Contains(string(md), "`"+typ+"`") {
			t.Errorf("type %s missing from docs/tracking/server-side.md", typ)
		}
	}
	if len(enum) != len(event.ValidTypes) {
		t.Errorf("schema enum %v has types the collector rejects", enum)
	}
}
