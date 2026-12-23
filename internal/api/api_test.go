package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeSites map[uint32][]sites.Site

func (f fakeSites) ListSitesByOrg(_ context.Context, orgID uint32) ([]sites.Site, error) {
	return f[orgID], nil
}

func (f fakeSites) SitesByIDs(_ context.Context, ids []uint32) ([]sites.Site, error) {
	var out []sites.Site
	for _, list := range f {
		for _, s := range list {
			if slices.Contains(ids, s.ID) {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

type fakeActivity struct {
	calls int
	err   error
}

func (f *fakeActivity) Activity(_ context.Context, orgID uint32) (map[uint32]sites.Activity, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	// Site 3 of org 1 has no events; org 2's activity must never show up for org 1.
	return map[uint32]map[uint32]sites.Activity{
		1: {1: {FirstEventAt: t0, LastEventAt: t0.Add(36 * time.Hour)}},
		2: {2: {FirstEventAt: t0, LastEventAt: t0}},
	}[orgID], nil
}

type fakeNames struct{ err error }

func (f fakeNames) OrgName(_ context.Context, orgID uint32) (string, error) {
	return fmt.Sprintf("Org %d", orgID), f.err
}

type fakeEngine struct {
	gotOrg   uint32
	gotScope semantic.Scope
	err      error
}

func (f *fakeEngine) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	f.gotOrg, f.gotScope = s.OrgID, s
	if f.err != nil {
		return nil, f.err
	}
	return &semantic.Result{Columns: []semantic.Column{{ID: "visitors", Kind: "metric", Type: "number"}}, Rows: [][]any{{42}}}, nil
}

// testVerifier resolves the test tokens: service tokens of org 1 (role admin) with different scopes.
type testVerifier struct{}

func svcToken(org uint32, scopes ...authz.Permission) authz.Principal {
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: org,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: scopes},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{org: {Role: authz.RoleAdmin}}}}
}

func (testVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	switch tok {
	case "org1":
		return svcToken(1, authz.StatsRead), nil
	case "writer":
		return svcToken(1, authz.StatsRead, authz.ConfigWrite, authz.SitesManage), nil
	case "ingest":
		return svcToken(1, authz.IngestWrite), nil
	case "legacy":
		p := svcToken(1, authz.StatsRead)
		p.Cred.Type = authz.CredLegacyToken
		return p, nil
	case "broken":
		return authz.Principal{}, errors.New("db down")
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

func (testVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

var testSites = fakeSites{
	1: {
		{ID: 1, OrgID: 1, Name: "Site A", Domain: "a.example", Timezone: "UTC", Currency: "EUR"},
		{ID: 3, OrgID: 1, Name: "Site C", Domain: "c.example", Timezone: "Europe/Berlin", Currency: "USD"},
	},
	2: {{ID: 2, OrgID: 2, Name: "Site B", Domain: "b.example", Timezone: "UTC", Currency: "EUR"}},
}

func newTestAPI(t *testing.T, eng *fakeEngine) humatest.TestAPI {
	return newTestAPIWith(t, Options{Engine: eng, Activity: &fakeActivity{}, Names: fakeNames{}})
}

// newTestAPIWith fills Sites, Auth and Version; o supplies the rest.
func newTestAPIWith(t *testing.T, o Options) humatest.TestAPI {
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	return humatest.Wrap(t, Register(http.NewServeMux(), o))
}

func bearer(tok string) string { return "Authorization: Bearer " + tok }

func TestAuth(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	tests := []struct {
		name string
		args []any
		want int
	}{
		{"missing", nil, http.StatusUnauthorized},
		{"unknown", []any{bearer("nope")}, http.StatusUnauthorized},
		{"wrong scheme", []any{"Authorization: Basic b3JnMQ=="}, http.StatusUnauthorized},
		{"lookup error", []any{bearer("broken")}, http.StatusInternalServerError},
		{"ok", []any{bearer("org1")}, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := api.Get("/api/v1/me", tt.args...)
			if resp.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", resp.Code, tt.want, resp.Body)
			}
			if tt.want == http.StatusUnauthorized && resp.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Error("missing WWW-Authenticate header")
			}
		})
	}
	resp := api.Get("/api/v1/me", bearer("org1"))
	if got, want := strings.TrimSpace(resp.Body.String()), `{"org_id":1,"org":{"id":1,"name":"Org 1"},"token_name":"","scopes":["stats:read"],"credential_type":"service_token","user":null,"orgs":[{"id":1,"name":"Org 1","role":"admin","visitor_data":false,"permissions":["org:read","sites:read","stats:read"],"sso_required":false}]}`; got != want {
		t.Errorf("me = %s, want %s", got, want)
	}
	failing := newTestAPIWith(t, Options{Names: fakeNames{err: errors.New("pg down")}})
	if resp := failing.Get("/api/v1/me", bearer("org1")); resp.Code != http.StatusInternalServerError || strings.Contains(resp.Body.String(), "pg down") {
		t.Errorf("name lookup failure: status = %d: %s", resp.Code, resp.Body)
	}
}

func TestSitesAndCatalog(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	resp := api.Get("/api/v1/sites", bearer("org1"))
	if resp.Code != http.StatusOK {
		t.Fatalf("sites status = %d: %s", resp.Code, resp.Body)
	}
	siteA := `{"id":1,"org_id":1,"name":"Site A","domain":"a.example","timezone":"UTC","currency":"EUR",` +
		`"visitor_log_enabled":false,"tracking_host":"","tracking_host_strict":false,"tracking_host_verified":false,"kind":"","all":false,"cross_site":false,"first_event_at":"2026-03-01T10:00:00Z","last_event_at":"2026-03-02T22:00:00Z","features":[]}`
	siteC := `{"id":3,"org_id":1,"name":"Site C","domain":"c.example","timezone":"Europe/Berlin","currency":"USD",` +
		`"visitor_log_enabled":false,"tracking_host":"","tracking_host_strict":false,"tracking_host_verified":false,"kind":"","all":false,"cross_site":false,"first_event_at":null,"last_event_at":null,"features":[]}`
	if got, want := strings.TrimSpace(resp.Body.String()), `{"sites":[`+siteA+`,`+siteC+`]}`; got != want {
		t.Errorf("sites = %s, want %s", got, want)
	}
	if resp := api.Get("/api/v1/sites", bearer("ingest")); resp.Code != http.StatusOK || strings.TrimSpace(resp.Body.String()) != `{"sites":[]}` {
		t.Errorf("ingest-only token: status = %d: %s, want no readable sites", resp.Code, resp.Body)
	}

	resp = api.Get("/api/v1/catalog", bearer("org1"))
	var cat struct {
		Metrics []map[string]string `json:"metrics"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &cat); err != nil || len(cat.Metrics) == 0 || cat.Metrics[0]["id"] != "visitors" {
		t.Errorf("catalog = %s (err %v)", resp.Body, err)
	}
}

func TestGetSite(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	tests := []struct {
		name, tok, path string
		want            int
		body            string
	}{
		{"own site with activity", "org1", "/api/v1/sites/1", http.StatusOK, `"first_event_at":"2026-03-01T10:00:00Z"`},
		{"own site without events", "org1", "/api/v1/sites/3", http.StatusOK, `"first_event_at":null,"last_event_at":null`},
		{"foreign site", "org1", "/api/v1/sites/2", http.StatusNotFound, "site not found"},
		{"unknown site", "org1", "/api/v1/sites/99", http.StatusNotFound, "site not found"},
		{"bad id", "org1", "/api/v1/sites/abc", http.StatusUnprocessableEntity, ""},
		{"missing scope", "ingest", "/api/v1/sites/1", http.StatusForbidden, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := api.Get(tt.path, bearer(tt.tok))
			if resp.Code != tt.want || !strings.Contains(resp.Body.String(), tt.body) {
				t.Errorf("status = %d, want %d; body %s lacks %s", resp.Code, tt.want, resp.Body, tt.body)
			}
		})
	}
}

func TestSiteActivity(t *testing.T) {
	act := &fakeActivity{}
	api := newTestAPIWith(t, Options{Activity: act})
	for range 3 {
		if resp := api.Get("/api/v1/sites", bearer("org1")); resp.Code != http.StatusOK {
			t.Fatalf("status = %d", resp.Code)
		}
	}
	if act.calls != 1 {
		t.Errorf("activity loaded %d times, want 1 (cached per org)", act.calls)
	}

	// Without activity (none wired, or ClickHouse down) sites are still listed, with null times.
	for name, o := range map[string]Options{
		"nil":     {},
		"failing": {Activity: &fakeActivity{err: errors.New("ch down")}},
	} {
		resp := newTestAPIWith(t, o).Get("/api/v1/sites", bearer("org1"))
		if resp.Code != http.StatusOK || strings.Count(resp.Body.String(), `"first_event_at":null`) != 2 {
			t.Errorf("%s activity: status = %d: %s", name, resp.Code, resp.Body)
		}
	}
}

func TestRunQuery(t *testing.T) {
	q := func(site uint32) map[string]any {
		return map[string]any{"site_ids": []uint32{site}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	}
	tests := []struct {
		name string
		tok  string
		body any
		err  error
		want int
	}{
		{"ok", "org1", q(1), nil, http.StatusOK},
		{"no auth", "", q(1), nil, http.StatusUnauthorized},
		{"foreign site", "org1", q(2), nil, http.StatusNotFound},
		{"unknown site", "org1", q(99), nil, http.StatusNotFound},
		{"missing scope", "ingest", q(1), nil, http.StatusForbidden},
		{"invalid query", "org1", q(1), fmt.Errorf("%w: unknown metric", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		{"timeout", "org1", q(1), fmt.Errorf("run query: %w", context.DeadlineExceeded), http.StatusGatewayTimeout},
		{"engine failure", "org1", q(1), errors.New("ch down"), http.StatusInternalServerError},
		{"visitor-level without visits:read", "org1", q(1), semantic.ErrVisitorLevel, http.StatusForbidden},
		{"missing metrics field", "org1", map[string]any{"site_ids": []uint32{1}, "from": "2026-01-01", "to": "2026-01-31"}, nil, http.StatusUnprocessableEntity},
		{"too many sites (refused before authorizing each)", "org1", map[string]any{"site_ids": slices.Repeat([]uint32{1}, 101), "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}, nil, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			eng := &fakeEngine{err: tt.err}
			api := newTestAPI(t, eng)
			args := []any{tt.body}
			if tt.tok != "" {
				args = append([]any{bearer(tt.tok)}, args...)
			}
			resp := api.Post("/api/v1/query", args...)
			if resp.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", resp.Code, tt.want, resp.Body)
			}
			if tt.want == http.StatusOK {
				if s := eng.gotScope; s.OrgID != 1 || !reflect.DeepEqual(s.SiteIDs, []uint32{1}) || s.VisitorLevel {
					t.Errorf("engine got scope %+v, want org 1, site 1, aggregate only (a service token without visitor data)", s)
				}
				if got, want := strings.TrimSpace(resp.Body.String()), `{"columns":[{"id":"visitors","kind":"metric","type":"number"}],"rows":[[42]]}`; got != want {
					t.Errorf("body = %s, want %s", got, want)
				}
			}
			if tt.err != nil && tt.want == http.StatusUnprocessableEntity && !strings.Contains(resp.Body.String(), "unknown metric") {
				t.Errorf("422 body lacks detail: %s", resp.Body)
			}
			if tt.want == http.StatusInternalServerError && strings.Contains(resp.Body.String(), "ch down") {
				t.Errorf("500 body leaks internal error: %s", resp.Body)
			}
		})
	}
}

func TestOpenAPISpec(t *testing.T) {
	b, err := OpenAPISpec("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		OpenAPI string `json:"openapi"`
		Info    struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths      map[string]map[string]struct{ OperationID string } `json:"paths"`
		Components struct {
			SecuritySchemes map[string]any `json:"securitySchemes"`
		} `json:"components"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.OpenAPI != "3.1.0" || spec.Info.Version != "1.2.3" || spec.Components.SecuritySchemes["bearer"] == nil {
		t.Errorf("unexpected spec header: %+v", spec)
	}
	want := map[string]string{
		"get /api/v1/me": "getMe", "get /api/v1/catalog": "getCatalog",
		"get /api/v1/sites": "listSites", "get /api/v1/sites/{id}": "getSite", "post /api/v1/query": "runQuery",
	}
	for k, id := range want {
		method, path, _ := strings.Cut(k, " ")
		if got := spec.Paths[path][method].OperationID; got != id {
			t.Errorf("%s operationId = %q, want %q", k, got, id)
		}
	}
}

func TestSpecAndDocsRoutes(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	for _, p := range []string{"/api/openapi.json", "/api/docs"} {
		if resp := api.Get(p); resp.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200 without auth", p, resp.Code)
		}
	}
}

// pat is a personal token of an owner with every scope: session-only operations must still refuse it.
func patVerifier() *auth.Authenticator {
	all := append(authz.RoleOwner.Permissions(true), authz.ConfigWrite)
	return auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		if tok != "pat" {
			return authz.Principal{}, false
		}
		return authz.Principal{Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 3, Scopes: all},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleOwner}}}}, true
	}), nil)
}

type principalsFunc func(string) (authz.Principal, bool)

func (f principalsFunc) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	if p, ok := f(tok); ok {
		return p, nil
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

func (principalsFunc) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func TestSessionOnlyRefusesTokens(t *testing.T) {
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: patVerifier(), Version: "test"}))
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/me/passkeys/options", nil},
		{http.MethodPost, "/api/v1/me/passkeys", map[string]any{"state": "x", "credential": map[string]any{}, "name": "k"}},
		{http.MethodPatch, "/api/v1/me", map[string]any{"name": "x"}},
		{http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": 1, "name": "t", "scopes": []string{"stats:read"}}},
		{http.MethodPost, "/api/v1/me/password", map[string]any{"password": "correct horse battery staple"}},
		{http.MethodGet, "/api/v1/me/sessions", nil},
		{http.MethodPost, "/api/v1/orgs/1/service-accounts", map[string]any{"name": "ci", "role": "viewer"}},
		{http.MethodPost, "/api/v1/orgs/1/service-accounts/1/tokens", map[string]any{"name": "t", "scopes": []string{"stats:read"}}},
		{http.MethodPatch, "/api/v1/orgs/1/service-accounts/1", map[string]any{"role": "admin"}},
		{http.MethodPatch, "/api/v1/orgs/1/service-accounts/1", map[string]any{"visitor_data": true}},
		{http.MethodPut, "/api/v1/orgs/1/policies", map[string]any{"mfa_required": true, "session_idle_minutes": 60, "session_max_hours": 24, "token_max_days": 30, "allow_non_expiring_tokens": false, "mcp_enabled": true}},
		{http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": "x"}},
	} {
		args := []any{bearer("pat")}
		if c.body != nil {
			args = append(args, c.body)
		}
		resp := api.Do(c.method, c.path, args...)
		if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), `"type":"session_required"`) {
			t.Errorf("%s %s with a PAT = %d %s, want 403 session_required", c.method, c.path, resp.Code, resp.Body)
		}
	}
	// GET /me accepts tokens.
	if resp := api.Get("/api/v1/me", bearer("pat")); resp.Code != http.StatusOK {
		t.Errorf("GET /me with a PAT = %d", resp.Code)
	}
}

func TestCSRFAndDeprecation(t *testing.T) {
	api := newTestAPI(t, &fakeEngine{})
	resp := api.Post("/api/v1/auth/logout", "Sec-Fetch-Site: cross-site")
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Body.String(), `"type":"csrf"`) {
		t.Errorf("cross-site POST without Authorization = %d %s, want 403 csrf", resp.Code, resp.Body)
	}
	resp = api.Post("/api/v1/auth/logout", "Origin: https://evil.example", "Host: stats.example")
	if resp.Code != http.StatusForbidden {
		t.Errorf("cross-origin POST = %d, want 403", resp.Code)
	}
	if resp := api.Post("/api/v1/auth/logout", "Sec-Fetch-Site: same-origin"); resp.Code != http.StatusNoContent {
		t.Errorf("same-origin POST = %d, want 204", resp.Code)
	}
	// Bearer requests carry no ambient credential: no CSRF check.
	q := map[string]any{"site_ids": []uint32{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	if resp := api.Post("/api/v1/query", bearer("org1"), "Sec-Fetch-Site: cross-site", q); resp.Code != http.StatusOK {
		t.Errorf("cross-site bearer POST = %d, want 200", resp.Code)
	}
	resp = api.Get("/api/v1/sites", bearer("legacy"))
	if resp.Code != http.StatusOK || resp.Header().Get("Deprecation") != "true" || resp.Header().Get("Sunset") != auth.Sunset {
		t.Errorf("legacy token: %d headers %v", resp.Code, resp.Header())
	}
	if resp := api.Get("/api/v1/sites", bearer("org1")); resp.Header().Get("Deprecation") != "" {
		t.Error("new tokens must not be deprecated")
	}
	resp = api.Get("/api/v1/sites/1", bearer("ingest"))
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Header().Get("WWW-Authenticate"), `error="insufficient_scope", scope="sites:read"`) {
		t.Errorf("insufficient scope: %d %v", resp.Code, resp.Header())
	}
}

// TestEveryOperationDeclaresPermission is the §4.4 check: every /api/v1 operation names its permission
// (x-adnek-permission) and, unless public, its security requirements.
func TestEveryOperationDeclaresPermission(t *testing.T) {
	b, err := OpenAPISpec("test")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Perm     string                `json:"x-adnek-permission"`
			Security []map[string][]string `json:"security"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	n := 0
	for path, ops := range spec.Paths {
		if !strings.HasPrefix(path, "/api/v1/") {
			continue
		}
		for method, o := range ops {
			n++
			switch {
			case o.Perm == "":
				t.Errorf("%s %s has no x-adnek-permission", method, path)
			case o.Perm != permPublic && len(o.Security) == 0:
				t.Errorf("%s %s (%s) has no security requirement", method, path, o.Perm)
			case o.Perm == permPublic && !strings.HasPrefix(path, "/api/v1/auth/") && !strings.HasPrefix(path, "/api/v1/invitations/") &&
				!strings.HasPrefix(path, "/api/v1/public/"):
				t.Errorf("%s %s is public outside auth/invitations/public", method, path)
			}
		}
	}
	if n < 50 {
		t.Errorf("only %d operations", n)
	}
}
