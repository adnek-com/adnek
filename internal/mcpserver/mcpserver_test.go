package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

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

type fakeActivity struct{}

func (fakeActivity) Activity(_ context.Context, orgID uint32) (map[uint32]sites.Activity, error) {
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	if orgID != 1 {
		return map[uint32]sites.Activity{2: {FirstEventAt: t0, LastEventAt: t0}}, nil
	}
	return map[uint32]sites.Activity{1: {FirstEventAt: t0, LastEventAt: t0.Add(time.Hour)}}, nil
}

type fakeEngine struct{ gotOrg uint32 }

func (f *fakeEngine) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	f.gotOrg = s.OrgID
	if slices.Contains(q.Metrics, "revenue") { // as semantic.Engine.Run reports the classes it compiled
		semantic.CostOf(ctx).AddClasses(semantic.ClassCommerce)
	}
	if len(q.Metrics) == 0 || q.Metrics[0] != "visitors" {
		return nil, errors.Join(semantic.ErrInvalidQuery, errors.New("unknown metric"))
	}
	return &semantic.Result{Columns: []semantic.Column{{ID: "visitors", Kind: "metric", Type: "number"}}, Rows: [][]any{{42}}}, nil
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

// testPolicies: org 1 allows MCP, with visitor data and configuration changes in its MCP scope ceiling.
var testPolicies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.VisitsRead, authz.ConfigWrite}}}

// testVerifier resolves the test tokens: service tokens of org 1 (role admin).
type testVerifier struct{}

func (testVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	scopes := map[string][]authz.Permission{"org1": {authz.StatsRead}, "ingest": {authz.IngestWrite}, "adk_legacy": {authz.StatsRead},
		"visits": {authz.StatsRead, authz.VisitsRead}}[tok]
	if scopes == nil {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 1,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: scopes},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}}, Policies: testPolicies}, nil
}

func (testVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

var testAuth = auth.New(testVerifier{}, nil)

type bearerRT string

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func setup(t *testing.T) (*httptest.Server, *fakeEngine) {
	t.Helper()
	eng := &fakeEngine{}
	s := fakeSites{
		1: {
			{ID: 1, OrgID: 1, Name: "Site A", Domain: "a.example", Timezone: "Europe/Berlin", Currency: "EUR"},
			{ID: 3, OrgID: 1, Name: "Site C", Domain: "c.example", Timezone: "UTC", Currency: "USD"},
		},
		2: {{ID: 2, OrgID: 2, Name: "Site B", Domain: "b.example", Timezone: "UTC", Currency: "EUR"}},
	}
	srv := httptest.NewServer(Handler(Options{Sites: s, Activity: fakeActivity{}, Engine: eng, Auth: testAuth, Version: "test"}))
	t.Cleanup(srv.Close)
	return srv, eng
}

func connect(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: bearerRT(token)}, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	var text string
	if res.StructuredContent != nil { // results with visitor data carry a marked text block; compare the data
		b, _ := json.Marshal(res.StructuredContent)
		return res, string(b)
	}
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return res, text
}

func TestUnauthenticated(t *testing.T) {
	srv, _ := setup(t)
	for _, tok := range []string{"", "nope"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token %q: status = %d, want 401", tok, resp.StatusCode)
		}
	}
}

func TestTools(t *testing.T) {
	srv, eng := setup(t)
	cs := connect(t, srv.URL, "org1")

	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tl.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %s not marked read-only", tool.Name)
		}
	}
	if got := strings.Join(names, ","); got != "explain_change,export_report,get_access,get_anomalies,get_catalog,get_digest,get_export,get_forecast,get_insights,get_org_state,get_own_website_traffic,get_site_state,get_timeseries,list_sites,query,render_chart,suggest_goals,verify_install" {
		t.Errorf("tools = %s", got)
	}

	// The principal must reach the handler: only org 1's site is listed.
	// Same site shape as REST listSites, including activity (null for sites without events).
	res, text := call(t, cs, "list_sites", map[string]any{})
	want := `{"sites":[{"id":1,"org_id":1,"name":"Site A","domain":"a.example","timezone":"Europe/Berlin","currency":"EUR",` +
		`"visitor_log_enabled":false,"tracking_host":"","tracking_host_strict":false,"tracking_host_verified":false,"kind":"","all":false,"cross_site":false,"first_event_at":"2026-03-01T10:00:00Z","last_event_at":"2026-03-01T11:00:00Z","features":[]},` +
		`{"id":3,"org_id":1,"name":"Site C","domain":"c.example","timezone":"UTC","currency":"USD",` +
		`"visitor_log_enabled":false,"tracking_host":"","tracking_host_strict":false,"tracking_host_verified":false,"kind":"","all":false,"cross_site":false,"first_event_at":null,"last_event_at":null,"features":[]}]}`
	var got, wantV any
	_ = json.Unmarshal([]byte(text), &got)
	_ = json.Unmarshal([]byte(want), &wantV)
	if res.IsError || !reflect.DeepEqual(got, wantV) {
		t.Errorf("list_sites = %v %s, want %s", res.IsError, text, want)
	}

	res, text = call(t, cs, "get_catalog", map[string]any{})
	if res.IsError || !strings.Contains(text, `"views_per_visit"`) {
		t.Errorf("get_catalog = %v %s", res.IsError, text)
	}

	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	res, text = call(t, cs, "query", q)
	if res.IsError {
		t.Fatalf("query error: %s", text)
	}
	var out semantic.Result
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Rows) != 1 {
		t.Errorf("query result = %s (%v)", text, err)
	}
	if eng.gotOrg != 1 {
		t.Errorf("engine got org %d, want 1", eng.gotOrg)
	}

	q["site_ids"] = []int{2}
	if res, text = call(t, cs, "query", q); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}

	q["site_ids"], q["metrics"] = []int{1}, []string{"bogus"}
	if res, text = call(t, cs, "query", q); !res.IsError || !strings.Contains(text, "unknown metric") {
		t.Errorf("invalid query: isError=%v %s", res.IsError, text)
	}
}

func TestMissingScope(t *testing.T) {
	srv, _ := setup(t)
	cs := connect(t, srv.URL, "ingest")
	if res, text := call(t, cs, "list_sites", map[string]any{}); res.IsError || !strings.Contains(text, `"sites":[]`) {
		t.Errorf("list_sites without sites:read must list nothing: isError=%v %s", res.IsError, text)
	}
	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	if res, text := call(t, cs, "query", q); !res.IsError || !strings.Contains(text, "stats:read") {
		t.Errorf("query: isError=%v %s", res.IsError, text)
	}
}

func TestLegacyTokenDeprecated(t *testing.T) {
	srv, _ := setup(t)
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer adk_legacy")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Deprecation") != "true" || resp.Header.Get("Sunset") == "" {
		t.Errorf("legacy token: %d %v", resp.StatusCode, resp.Header)
	}
}
