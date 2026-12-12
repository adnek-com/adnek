//go:build integration

package api_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
)

// deletedEvents records DeleteSiteEvents calls.
type deletedEvents struct {
	mu    sync.Mutex
	sites []uint32
	done  chan struct{}
}

func (d *deletedEvents) DeleteSiteEvents(_ context.Context, _, siteID uint32) error {
	d.mu.Lock()
	d.sites = append(d.sites, siteID)
	d.mu.Unlock()
	d.done <- struct{}{}
	return nil
}

// TestOrgManagement covers GET/POST /orgs and GET/PATCH/DELETE /orgs/{id} on Postgres: who may create, rename and
// delete, typed confirmation, step-up, cascade and the background event deletion.
func TestOrgManagement(t *testing.T) {
	h := newHarness(t)
	events := &deletedEvents{done: make(chan struct{}, 4)}
	refreshed := 0
	opts := api.Options{
		Sites: h.db, Names: h.db, Auth: auth.New(h.svc, nil), IAM: h.svc, Audit: &audit.Writer{Store: h.db}, Mail: h.mail,
		BaseURL: "https://adnek.test", Version: "test", AuditLog: h.db, SiteWriter: h.db,
		Orgs: h.db, OrgDefaults: h.db, AllowOrgCreate: true, SiteEvents: events, SitesChanged: func() { refreshed++ },
	}
	h.api = humatest.Wrap(t, api.Register(http.NewServeMux(), opts))
	owner := h.login("owner@a.example")
	_, analyst := h.member("analyst@a.example", authz.RoleAnalyst, true)
	_, admin := h.member("admin@a.example", authz.RoleAdmin, true)

	// List: every org of the caller with its role.
	orgs := h.expect(http.StatusOK, h.do(analyst, http.MethodGet, "/api/v1/orgs", nil))["orgs"].([]any)
	if len(orgs) != 1 || orgs[0].(map[string]any)["name"] != "Org A" || orgs[0].(map[string]any)["role"] != "analyst" {
		t.Fatalf("orgs = %v", orgs)
	}

	// Create: any signed-in user, who becomes owner; blank names are 422.
	h.expect(http.StatusUnprocessableEntity, h.do(analyst, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "   "}))
	h.expect(http.StatusUnauthorized, h.do("", http.MethodPost, "/api/v1/orgs", map[string]any{"name": "X"}))
	m := h.expect(http.StatusCreated, h.do(analyst, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "  Side project "}))
	if m["name"] != "Side project" || m["role"] != "owner" {
		t.Fatalf("created = %v", m)
	}
	side := uint32(m["id"].(float64))
	orgs = h.expect(http.StatusOK, h.do(analyst, http.MethodGet, "/api/v1/orgs", nil))["orgs"].([]any)
	if len(orgs) != 2 {
		t.Fatalf("orgs after create = %v", orgs)
	}
	// The new org is invisible to others (404), and a token cannot create orgs (session only).
	h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/orgs/%d", side), nil))
	pat := c(h.expect(http.StatusCreated, h.do(analyst, http.MethodPost, "/api/v1/me/tokens",
		map[string]any{"org_id": side, "name": "t", "scopes": []string{"stats:read"}}))["token"].(string))
	h.expect(http.StatusForbidden, h.do(pat, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "Y"}))

	// Instance policy: ADNEK_ALLOW_ORG_CREATE=false leaves creation to instance admins (the bootstrap owner).
	opts.AllowOrgCreate = false
	h.api = humatest.Wrap(t, api.Register(http.NewServeMux(), opts))
	if p := h.expect(http.StatusForbidden, h.do(analyst, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "Z"})); p["type"] != "policy_denied" {
		t.Errorf("non-admin create = %v", p)
	}
	extra := uint32(h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/orgs", map[string]any{"name": "Extra"}))["id"].(float64))

	// Rename: org:manage (owner, admin), not analyst.
	path := h.orgPath("")
	h.expect(http.StatusForbidden, h.do(analyst, http.MethodPatch, path, map[string]any{"name": "Nope"}))
	if m := h.expect(http.StatusOK, h.do(admin, http.MethodPatch, path, map[string]any{"name": "Org A2"})); m["name"] != "Org A2" || m["role"] != "admin" {
		t.Errorf("renamed = %v", m)
	}
	if m := h.expect(http.StatusOK, h.do(analyst, http.MethodGet, path, nil)); m["name"] != "Org A2" {
		t.Errorf("get after rename = %v", m)
	}

	// Default site type: org:manage sets it alone (the name stays), /me and createSite
	// without a profile use it, an explicit profile still wins. Sites go to Extra, so Org A's deletion below is unchanged.
	if m := h.expect(http.StatusOK, h.do(analyst, http.MethodGet, path, nil)); m["default_site_profile"] != "website" {
		t.Errorf("default profile before = %v", m)
	}
	h.expect(http.StatusForbidden, h.do(analyst, http.MethodPatch, path, map[string]any{"default_site_profile": "shop"}))
	h.expect(http.StatusUnprocessableEntity, h.do(admin, http.MethodPatch, path, map[string]any{"default_site_profile": "blog"}))
	if m := h.expect(http.StatusOK, h.do(admin, http.MethodPatch, path, map[string]any{"default_site_profile": "saas"})); m["name"] != "Org A2" || m["default_site_profile"] != "saas" {
		t.Errorf("default profile set = %v", m)
	}
	extraPath := fmt.Sprintf("/api/v1/orgs/%d", extra)
	h.expect(http.StatusOK, h.do(owner, http.MethodPatch, extraPath, map[string]any{"default_site_profile": "shop"}))
	for _, o := range h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/me", nil))["orgs"].([]any) {
		if o := o.(map[string]any); o["id"] == float64(extra) && o["default_site_profile"] != "shop" {
			t.Errorf("me org = %v", o)
		}
	}
	newSite := func(domain string, more map[string]any) map[string]any {
		body := map[string]any{"org_id": extra, "name": domain, "domain": domain, "timezone": "UTC", "currency": "EUR"}
		for k, v := range more {
			body[k] = v
		}
		return h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/sites", body))
	}
	if s := newSite("shop.extra.example", nil); s["profile"] != "shop" || !slices.Contains(s["modules"].([]any), any("ecommerce")) {
		t.Errorf("site with the org default = %v / %v", s["profile"], s["modules"])
	}
	if s := newSite("blog.extra.example", map[string]any{"profile": "website"}); s["profile"] != "website" {
		t.Errorf("explicit profile = %v", s["profile"])
	}

	// Delete: owner only, session only, typed confirmation, step-up.
	h.expect(http.StatusForbidden, h.do(admin, http.MethodDelete, path, map[string]any{"confirm_name": "Org A2"}))
	h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodDelete, path, map[string]any{"confirm_name": "Org A"}))
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if p := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodDelete, path, map[string]any{"confirm_name": "Org A2"})); p["type"] != "reauth_required" {
		t.Errorf("stale delete = %v", p)
	}
	owner = session(h.do(owner, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
	h.expect(http.StatusNoContent, h.do(owner, http.MethodDelete, path, map[string]any{"confirm_name": " Org A2 "}))
	<-events.done
	if !slices.Equal(events.sites, []uint32{h.site}) || refreshed == 0 {
		t.Errorf("event deletion for sites %v (want [%d]), registry refreshed %d times", events.sites, h.site, refreshed)
	}
	h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, path, nil))
	h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", h.site), nil))
	orgs = h.expect(http.StatusOK, h.do(analyst, http.MethodGet, "/api/v1/orgs", nil))["orgs"].([]any)
	if len(orgs) != 1 || uint32(orgs[0].(map[string]any)["id"].(float64)) != side {
		t.Errorf("analyst orgs after delete = %v", orgs)
	}
	if ids := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/orgs", nil))["orgs"].([]any); len(ids) != 1 ||
		uint32(ids[0].(map[string]any)["id"].(float64)) != extra {
		t.Errorf("owner orgs after delete = %v", ids)
	}
	var n int
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE action IN ('org.created', 'org.renamed', 'org.updated', 'org.deleted')`).Scan(&n); err != nil || n != 6 {
		t.Errorf("org audit events = %d, %v; want 6 (3 created, 1 renamed, 2 updated)", n, err)
	}
}
