package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// memSites is an in-memory SiteStore + SiteWriter with the store's normalisation and domain uniqueness.
type memSites struct {
	mu    sync.Mutex
	next  uint32
	m     map[uint32]sites.Site
	trash map[uint32]sites.Site
	// verified are the tracking host claims proven by DNS TXT, by host: the org that verified it (HostProofStore).
	verified map[string]uint32
	noClaim  bool // TrackingHostClaim answers sites.ErrNoHostClaim (an operator freed the host)
}

func newMemSites(list ...sites.Site) *memSites {
	f := &memSites{next: 100, m: map[uint32]sites.Site{}}
	for _, s := range list {
		f.m[s.ID] = s
	}
	return f
}

func (f *memSites) ListSitesByOrg(_ context.Context, orgID uint32) ([]sites.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sites.Site
	for _, s := range f.m {
		if s.OrgID == orgID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *memSites) SitesByIDs(_ context.Context, ids []uint32) ([]sites.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sites.Site
	for _, id := range ids {
		if s, ok := f.m[id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *memSites) put(orgID uint32, s sites.Site) (sites.Site, error) {
	if err := s.Normalize(); err != nil {
		return sites.Site{}, err
	}
	for _, o := range f.m {
		if o.OrgID == orgID && o.ID != s.ID && o.Domain == s.Domain {
			return sites.Site{}, sites.ErrSiteExists
		}
	}
	s.OrgID = orgID
	s.TrackingHostVerified = s.TrackingHost != "" && f.verified[s.TrackingHost] == orgID // a pending claim blocks nobody
	f.m[s.ID] = s
	return s, nil
}

// TrackingHostClaim and RecordHostProof are the claims of migration 00137: token tok-<org>, first verifier wins.
func (f *memSites) TrackingHostClaim(_ context.Context, orgID uint32, host string) (sites.HostClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noClaim {
		return sites.HostClaim{}, sites.ErrNoHostClaim
	}
	return sites.HostClaim{OrgID: orgID, Host: host, Token: fmt.Sprintf("tok-%d", orgID), Verified: f.verified[host] == orgID}, nil
}

func (f *memSites) RecordHostProof(_ context.Context, orgID uint32, host string, proven bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !proven {
		return nil
	}
	if o, ok := f.verified[host]; ok && o != orgID {
		return sites.ErrTrackingHostTaken
	}
	if f.verified == nil {
		f.verified = map[string]uint32{}
	}
	f.verified[host] = orgID
	for id, s := range f.m {
		if s.OrgID == orgID && s.TrackingHost == host {
			s.TrackingHostVerified = true
			f.m[id] = s
		}
	}
	return nil
}

func (f *memSites) AddSite(_ context.Context, orgID uint32, s sites.Site) (sites.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	s.ID, s.VisitorLogEnabled = f.next, true
	return f.put(orgID, s)
}

func (f *memSites) UpdateSite(_ context.Context, orgID uint32, s sites.Site) (sites.Site, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o, ok := f.m[s.ID]; !ok || o.OrgID != orgID {
		return sites.Site{}, sites.ErrSiteNotFound
	}
	return f.put(orgID, s)
}

func (f *memSites) DeleteSite(_ context.Context, orgID, siteID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o, ok := f.m[siteID]; ok && o.OrgID == orgID {
		delete(f.m, siteID)
		return nil
	}
	if o, ok := f.trash[siteID]; ok && o.OrgID == orgID { // the store deletes trashed sites too
		delete(f.trash, siteID)
		return nil
	}
	return sites.ErrSiteNotFound
}

func (f *memSites) TrashSite(_ context.Context, orgID, siteID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.m[siteID]
	if !ok || o.OrgID != orgID {
		return sites.ErrSiteNotFound
	}
	if f.trash == nil {
		f.trash = map[uint32]sites.Site{}
	}
	f.trash[siteID] = o
	delete(f.m, siteID)
	return nil
}

func (f *memSites) RestoreSite(_ context.Context, orgID, siteID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.trash[siteID]
	if !ok || o.OrgID != orgID {
		return sites.ErrSiteNotFound
	}
	f.m[siteID] = o
	delete(f.trash, siteID)
	return nil
}

func (f *memSites) TrashedSites(_ context.Context, orgID uint32) ([]sites.TrashedSite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sites.TrashedSite
	for _, s := range f.trash {
		if s.OrgID == orgID {
			out = append(out, sites.TrashedSite{ID: s.ID, OrgID: s.OrgID, Name: s.Name, Domain: s.Domain, Kind: s.Kind})
		}
	}
	return out, nil
}

type deletedEvents chan [2]uint32

func (d deletedEvents) DeleteSiteEvents(_ context.Context, orgID, siteID uint32) error {
	d <- [2]uint32{orgID, siteID}
	return nil
}

// principals resolves test bearer tokens; the session cookie "multi" is a user in orgs 1 and 2.
type principals map[string]authz.Principal

func (p principals) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	if pr, ok := p[tok]; ok {
		return pr, nil
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

func (p principals) AuthenticateSession(_ context.Context, c string) (authz.Principal, iam.Session, error) {
	if pr, ok := p[c]; ok {
		return pr, iam.Session{}, nil
	}
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func tokenUser(org uint32, role authz.OrgRole, scopes ...authz.Permission) authz.Principal {
	return authz.Principal{Kind: authz.KindUser, UserID: int64(org)*10 + 1, OrgID: org, AAL: 2,
		Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 1, Scopes: scopes},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{org: {Role: role}}}}
}

func newSitesAPI(t *testing.T) (humatest.TestAPI, *memSites, deletedEvents, *int) {
	store := newMemSites(
		sites.Site{ID: 1, OrgID: 1, Name: "Site A", Domain: "a.example", Timezone: "UTC", Currency: "EUR", VisitorLogEnabled: true},
		sites.Site{ID: 2, OrgID: 2, Name: "Site B", Domain: "b.example", Timezone: "UTC", Currency: "EUR", VisitorLogEnabled: true},
	)
	multi := authz.Principal{Kind: authz.KindUser, UserID: 7, AAL: 2, AuthTime: time.Now(),
		Cred:   authz.Credential{Type: authz.CredSession, ID: 9},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleOwner}, 2: {Role: authz.RoleViewer}}}}
	verifier := principals{
		"admin1":   tokenUser(1, authz.RoleAdmin),
		"admin2":   tokenUser(2, authz.RoleAdmin),
		"analyst1": tokenUser(1, authz.RoleAnalyst),
		"stats1":   tokenUser(1, authz.RoleAdmin, authz.StatsRead),
		"multi":    multi,
		"stale":    func(p authz.Principal) authz.Principal { p.AuthTime = time.Now().Add(-time.Hour); return p }(multi),
	}
	events := make(deletedEvents, 4)
	refreshed := 0
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: store, SiteWriter: store, SiteEvents: events, ResourceOrgs: store, Auth: auth.New(verifier, nil),
		BaseURL: "https://stats.example/", Version: "test", SitesChanged: func() { refreshed++ },
	}))
	return api, store, events, &refreshed
}

func TestCreateSite(t *testing.T) {
	api, store, _, refreshed := newSitesAPI(t)
	body := map[string]any{"name": "Shop", "domain": "https://Shop.Example:8443/x", "timezone": "Europe/Berlin", "currency": "USD"}
	resp := api.Post("/api/v1/sites", bearer("admin1"), body)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", resp.Code, resp.Body)
	}
	var got struct {
		ID           uint32  `json:"id"`
		OrgID        uint32  `json:"org_id"`
		Domain       string  `json:"domain"`
		Snippet      string  `json:"snippet"`
		FirstEventAt *string `json:"first_event_at"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OrgID != 1 || got.Domain != "shop.example" || got.FirstEventAt != nil ||
		got.Snippet != `<script defer src="https://stats.example/adnek.js" data-site="101" data-domains="shop.example"></script>` {
		t.Errorf("created = %+v", got)
	}
	if s, ok := store.m[got.ID]; !ok || s.Timezone != "Europe/Berlin" || s.Currency != "USD" {
		t.Errorf("stored = %+v", s)
	}
	if *refreshed != 1 {
		t.Errorf("registry refreshed %d times, want 1", *refreshed)
	}

	tests := []struct {
		name string
		auth string
		body map[string]any
		want int
	}{
		{"duplicate domain", bearer("admin1"), map[string]any{"name": "Again", "domain": "SHOP.example", "timezone": "UTC", "currency": "EUR"}, http.StatusConflict},
		{"same domain other org", bearer("admin2"), map[string]any{"name": "Theirs", "domain": "shop.example", "timezone": "UTC", "currency": "EUR"}, http.StatusCreated},
		{"bad domain", bearer("admin1"), map[string]any{"name": "X", "domain": "not a domain", "timezone": "UTC", "currency": "EUR"}, http.StatusUnprocessableEntity},
		{"bad timezone", bearer("admin1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "Mars/Base", "currency": "EUR"}, http.StatusUnprocessableEntity},
		{"bad currency", bearer("admin1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "XXX"}, http.StatusUnprocessableEntity},
		{"lowercase currency", bearer("admin1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "eur"}, http.StatusUnprocessableEntity},
		{"missing name", bearer("admin1"), map[string]any{"domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusUnprocessableEntity},
		{"blank name", bearer("admin1"), map[string]any{"name": "  ", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusUnprocessableEntity},
		{"analyst", bearer("analyst1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusForbidden},
		{"token without scope", bearer("stats1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusForbidden},
		{"foreign org", bearer("admin1"), map[string]any{"org_id": 2, "name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusNotFound},
		{"no credential", "", map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusUnauthorized},
		{"session, several orgs, no org_id", "Cookie: " + auth.CookieName + "=multi", map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusUnprocessableEntity},
		{"session, viewer org", "Cookie: " + auth.CookieName + "=multi", map[string]any{"org_id": 2, "name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusForbidden},
		{"session, owner org", "Cookie: " + auth.CookieName + "=multi", map[string]any{"org_id": 1, "name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"}, http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := []any{tt.body}
			if tt.auth != "" {
				args = []any{tt.auth, tt.body}
			}
			if resp := api.Post("/api/v1/sites", args...); resp.Code != tt.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tt.want, resp.Body)
			}
		})
	}
}

func TestUpdateSite(t *testing.T) {
	api, store, _, refreshed := newSitesAPI(t)
	resp := api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"name": "Renamed", "domain": "bücher.example"})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"domain":"xn--bcher-kva.example"`) ||
		!strings.Contains(resp.Body.String(), `"name":"Renamed"`) || !strings.Contains(resp.Body.String(), `"timezone":"UTC"`) {
		t.Fatalf("patch = %d: %s", resp.Code, resp.Body)
	}
	if s := store.m[1]; s.Name != "Renamed" || s.Currency != "EUR" {
		t.Errorf("stored = %+v", s)
	}
	if *refreshed != 1 {
		t.Errorf("refreshed = %d", *refreshed)
	}
	if resp := api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{}); resp.Code != http.StatusOK || *refreshed != 1 {
		t.Errorf("empty patch = %d (refreshed %d): %s", resp.Code, *refreshed, resp.Body)
	}
	store.m[1] = func(s sites.Site) sites.Site { s.VisitorLogEnabled = true; return s }(store.m[1])
	resp = api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"visitor_log_enabled": false})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"visitor_log_enabled":false`) || store.m[1].VisitorLogEnabled || *refreshed != 2 {
		t.Errorf("visitor log off = %d (refreshed %d): %s", resp.Code, *refreshed, resp.Body)
	}
	resp = api.Patch("/api/v1/sites/1", bearer("admin1"), map[string]any{"features": []string{"ecommerce", "search"}})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"features":["ecommerce","internal_search"]`) || !store.m[1].HasFeature(sites.FeatureEcommerce) || *refreshed != 3 {
		t.Errorf("ecommerce on = %d (refreshed %d): %s", resp.Code, *refreshed, resp.Body)
	}
	_, _ = store.AddSite(t.Context(), 1, sites.Site{Name: "Other", Domain: "other.example"})
	for name, tt := range map[string]struct {
		path, auth string
		body       map[string]any
		want       int
	}{
		"taken domain":        {"/api/v1/sites/1", bearer("admin1"), map[string]any{"domain": "other.example"}, http.StatusConflict},
		"bad timezone":        {"/api/v1/sites/1", bearer("admin1"), map[string]any{"timezone": "Nowhere"}, http.StatusUnprocessableEntity},
		"empty name":          {"/api/v1/sites/1", bearer("admin1"), map[string]any{"name": ""}, http.StatusUnprocessableEntity},
		"foreign site":        {"/api/v1/sites/2", bearer("admin1"), map[string]any{"name": "Mine"}, http.StatusNotFound},
		"unknown site":        {"/api/v1/sites/999", bearer("admin1"), map[string]any{"name": "Mine"}, http.StatusNotFound},
		"analyst":             {"/api/v1/sites/1", bearer("analyst1"), map[string]any{"name": "Mine"}, http.StatusForbidden},
		"scope too weak":      {"/api/v1/sites/1", bearer("stats1"), map[string]any{"name": "Mine"}, http.StatusForbidden},
		"analyst visitor log": {"/api/v1/sites/1", bearer("analyst1"), map[string]any{"visitor_log_enabled": true}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := api.Patch(tt.path, tt.auth, tt.body); resp.Code != tt.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tt.want, resp.Body)
			}
		})
	}
	if resp := api.Patch("/api/v1/sites/1", map[string]any{"name": "x"}); resp.Code != http.StatusUnauthorized {
		t.Errorf("anonymous patch = %d", resp.Code)
	}
}

// TestDeleteSite: deleting a site is sensitive (session with step-up only); a token with sites:delete cannot.
func TestDeleteSite(t *testing.T) {
	api, store, events, refreshed := newSitesAPI(t)
	owner := "Cookie: " + auth.CookieName + "=multi" // owner of org 1, viewer of org 2, signed in just now
	for name, tt := range map[string]struct {
		path, auth, confirm string
		want                int
		problem             string
	}{
		"wrong name":    {"/api/v1/sites/1", owner, "Site", http.StatusUnprocessableEntity, ""},
		"viewer":        {"/api/v1/sites/2", owner, "Site B", http.StatusForbidden, ""},
		"unknown site":  {"/api/v1/sites/999", owner, "x", http.StatusNotFound, ""},
		"admin token":   {"/api/v1/sites/1", bearer("admin1"), "Site A", http.StatusForbidden, authz.ReasonSessionRequired},
		"analyst token": {"/api/v1/sites/1", bearer("analyst1"), "Site A", http.StatusForbidden, authz.ReasonSessionRequired},
		"stale session": {"/api/v1/sites/1", "Cookie: " + auth.CookieName + "=stale", "Site A", http.StatusUnauthorized, authz.ReasonReauth},
	} {
		t.Run(name, func(t *testing.T) {
			resp := api.Delete(tt.path, tt.auth, map[string]any{"confirm_name": tt.confirm})
			if resp.Code != tt.want || !strings.Contains(resp.Body.String(), tt.problem) {
				t.Errorf("status = %d, want %d %s: %s", resp.Code, tt.want, tt.problem, resp.Body)
			}
		})
	}
	if resp := api.Delete("/api/v1/sites/1", owner); resp.Code != http.StatusBadRequest { // body required
		t.Errorf("delete without body = %d: %s", resp.Code, resp.Body)
	}
	if len(store.m) != 2 || *refreshed != 0 {
		t.Fatalf("rejected deletes changed state: %d sites, %d refreshes", len(store.m), *refreshed)
	}

	if resp := api.Delete("/api/v1/sites/1", owner, map[string]any{"confirm_name": "Site A"}); resp.Code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", resp.Code, resp.Body)
	}
	if _, ok := store.m[1]; ok || *refreshed != 1 {
		t.Errorf("site still stored or registry not refreshed (%d)", *refreshed)
	}
	select {
	case got := <-events:
		if got != [2]uint32{1, 1} {
			t.Errorf("deleted events of %v, want org 1 site 1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("events were not deleted")
	}
	if resp := api.Delete("/api/v1/sites/1", owner, map[string]any{"confirm_name": "Site A"}); resp.Code != http.StatusNotFound {
		t.Errorf("second delete = %d", resp.Code)
	}
}

func TestSiteWritesUnavailable(t *testing.T) {
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: newMemSites(sites.Site{ID: 1, OrgID: 1, Name: "A", Domain: "a.example"}),
		Auth:  auth.New(principals{"admin1": tokenUser(1, authz.RoleAdmin)}, nil),
	}))
	resp := api.Post("/api/v1/sites", bearer("admin1"), map[string]any{"name": "X", "domain": "x.example", "timezone": "UTC", "currency": "EUR"})
	if resp.Code != http.StatusServiceUnavailable {
		t.Errorf("create without writer = %d", resp.Code)
	}
}

// TestFeatureListFitsSchema: createSite and updateSite accept every known feature at once (the schema's maxItems
// must not fall behind sites.AllFeatures).
func TestFeatureListFitsSchema(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeFor[SiteCreate](), reflect.TypeFor[SitePatch]()} {
		f, _ := typ.FieldByName("Features")
		if n, err := strconv.Atoi(f.Tag.Get("maxItems")); err != nil || n < len(sites.AllFeatures) {
			t.Errorf("%s.Features maxItems = %q, want >= %d (sites.AllFeatures)", typ.Name(), f.Tag.Get("maxItems"), len(sites.AllFeatures))
		}
	}
}

// TestTrashSite: a person moves a site to the trash (a token cannot, not even with sites:delete); it is then gone from
// every lookup, listed in the org's trash and restored by an owner or admin in a browser session.
func TestTrashSite(t *testing.T) {
	api, store, _, refreshed := newSitesAPI(t)
	owner := "Cookie: " + auth.CookieName + "=multi" // owner of org 1, viewer of org 2
	for name, tt := range map[string]struct {
		path, auth, confirm string
		want                int
	}{
		"token with sites:delete": {"/api/v1/sites/1/trash", bearer("admin1"), "Site A", http.StatusForbidden},
		"wrong name":              {"/api/v1/sites/1/trash", owner, "Site B", http.StatusUnprocessableEntity},
		"viewer":                  {"/api/v1/sites/2/trash", owner, "Site B", http.StatusForbidden},
	} {
		if resp := api.Post(tt.path, tt.auth, map[string]any{"confirm_name": tt.confirm}); resp.Code != tt.want {
			t.Errorf("%s: %d, want %d: %s", name, resp.Code, tt.want, resp.Body)
		}
	}
	if resp := api.Post("/api/v1/sites/1/trash", owner, map[string]any{"confirm_name": "Site A"}); resp.Code != http.StatusNoContent || *refreshed != 1 {
		t.Fatalf("trash = %d (refreshed %d): %s", resp.Code, *refreshed, resp.Body)
	}
	if resp := api.Get("/api/v1/sites/1", owner); resp.Code != http.StatusNotFound {
		t.Errorf("trashed site readable: %d", resp.Code)
	}
	if resp := api.Get("/api/v1/orgs/1/trash", owner); resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"name":"Site A"`) {
		t.Errorf("trash list = %d: %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/orgs/1/trash", bearer("analyst1")); resp.Code != http.StatusForbidden {
		t.Errorf("analyst lists the trash: %d", resp.Code)
	}
	if resp := api.Post("/api/v1/orgs/1/trash/1/restore", bearer("admin1"), map[string]any{}); resp.Code != http.StatusForbidden {
		t.Errorf("token restores: %d", resp.Code)
	}
	if resp := api.Post("/api/v1/orgs/1/trash/1/restore", owner, map[string]any{}); resp.Code != http.StatusNoContent {
		t.Fatalf("restore = %d: %s", resp.Code, resp.Body)
	}
	if _, ok := store.m[1]; !ok || *refreshed != 2 {
		t.Errorf("not restored (refreshed %d)", *refreshed)
	}
	if resp := api.Post("/api/v1/orgs/1/trash/1/restore", owner, map[string]any{}); resp.Code != http.StatusNotFound {
		t.Errorf("restore twice = %d", resp.Code)
	}
}

// TestDeleteTrashedSite: "Delete permanently" in the trash is deleteSite on the trashed site, with the same rules
// (session with a fresh sign-in, confirm_name, sites:delete).
func TestDeleteTrashedSite(t *testing.T) {
	api, store, events, _ := newSitesAPI(t)
	for _, id := range []uint32{1, 2} {
		if err := store.TrashSite(context.Background(), id, id); err != nil {
			t.Fatal(err)
		}
	}
	owner := "Cookie: " + auth.CookieName + "=multi"
	for name, tt := range map[string]struct {
		path, auth, confirm string
		want                int
	}{
		"token":         {"/api/v1/sites/1", bearer("admin1"), "Site A", http.StatusForbidden},
		"stale session": {"/api/v1/sites/1", "Cookie: " + auth.CookieName + "=stale", "Site A", http.StatusUnauthorized},
		"wrong name":    {"/api/v1/sites/1", owner, "Site B", http.StatusUnprocessableEntity},
		"viewer":        {"/api/v1/sites/2", owner, "Site B", http.StatusForbidden},
		"unknown":       {"/api/v1/sites/999", owner, "x", http.StatusNotFound},
	} {
		if resp := api.Delete(tt.path, tt.auth, map[string]any{"confirm_name": tt.confirm}); resp.Code != tt.want {
			t.Errorf("%s: %d, want %d: %s", name, resp.Code, tt.want, resp.Body)
		}
	}
	if resp := api.Delete("/api/v1/sites/1", owner, map[string]any{"confirm_name": "Site A"}); resp.Code != http.StatusNoContent {
		t.Fatalf("delete from the trash = %d: %s", resp.Code, resp.Body)
	}
	if _, ok := store.trash[1]; ok {
		t.Error("site still in the trash")
	}
	select {
	case got := <-events:
		if got != [2]uint32{1, 1} {
			t.Errorf("deleted events of %v, want org 1 site 1", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("events were not deleted")
	}
}
