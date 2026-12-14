//go:build integration

package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/oauth"
)

// TestOAuthMCPEndToEnd is the MCP auth conformance flow against the running server: 401 with
// resource_metadata → discovery → CIMD client with the go-sdk OAuth handler → consent → tools/list (filtered by role,
// not by scope) → insufficient_scope on a tool the grant lacks → step-up → query; Connected apps list and revoke;
// grant revocation by a password reset.
func TestOAuthMCPEndToEnd(t *testing.T) {
	// The client metadata document is served on loopback, which the production SSRF guard refuses.
	docs := http.NewServeMux()
	cimd := httptest.NewTLSServer(docs)
	t.Cleanup(cimd.Close)
	clientID := cimd.URL + "/client.json"
	docs.HandleFunc("GET /client.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"E2E Agent","redirect_uris":["http://127.0.0.1/callback"],
			"grant_types":["authorization_code","refresh_token"],"token_endpoint_auth_method":"none"}`, clientID)
	})
	testOAuthDeps = func(d *oauth.Deps) { d.CIMDClient = cimd.Client() }
	t.Cleanup(func() { testOAuthDeps = nil })

	s := startStack(t)
	anon := cred{}
	setupTok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(anon, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": setupTok,
		"email": "admin@a.example", "password": pw, "name": "Ada", "org_name": "Org A", "site_name": "Site A", "domain": "a.example",
		"timezone": "Europe/Berlin"}))
	orgA, siteA := uint32(r.body["org_ids"].([]any)[0].(float64)), r.num("site_id")
	ana := s.member("ana@a.example", orgA, authz.RoleAnalyst)
	sess := cred{cookie: s.login("ana@a.example")}

	// 401 with the discovery pointer; the metadata documents are mounted and /oauth/consent stays with the SPA.
	r = s.do(anon, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	ch, _ := oauthex.ParseWWWAuthenticate(r.header.Values("WWW-Authenticate"))
	if r.code != 401 || len(ch) != 1 || ch[0].Params["resource_metadata"] != s.base+"/.well-known/oauth-protected-resource/mcp" ||
		ch[0].Params["scope"] != "stats:read" {
		t.Fatalf("unauthenticated /mcp = %d %+v", r.code, ch)
	}
	if m := s.must(200, s.do(anon, http.MethodGet, "/.well-known/oauth-authorization-server", nil)); m.str("issuer") != s.base ||
		m.str("registration_endpoint") != s.base+"/oauth/register" {
		t.Errorf("AS metadata = %s", m.raw)
	}
	if c := s.do(anon, http.MethodGet, "/oauth/consent?x=1", nil); strings.Contains(c.raw, "login_required") || c.code == http.StatusMethodNotAllowed {
		t.Errorf("/oauth/consent captured by the OAuth server: %d %s", c.code, c.raw)
	}

	// The browser part: authorize → consent screen (details) → approve everything requested.
	var rounds atomic.Int32
	var lastScope string
	browser := func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
		rounds.Add(1)
		u, _ := url.Parse(args.URL)
		lastScope = u.Query().Get("scope")
		res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(args.URL)
		if err != nil {
			return nil, err
		}
		res.Body.Close()
		loc, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusFound || loc.Path != "/oauth/consent" {
			return nil, fmt.Errorf("authorize = %d %s", res.StatusCode, loc)
		}
		d := s.must(200, s.do(sess, http.MethodGet, "/oauth/authorize/details?"+loc.RawQuery, nil))
		scopes := d.body["orgs"].([]any)[0].(map[string]any)["scopes"]
		dec := s.must(200, s.do(sess, http.MethodPost, "/oauth/authorize/decision", map[string]any{
			"request": loc.RawQuery, "approve": true, "org_id": orgA, "scopes": scopes}))
		cb, _ := url.Parse(dec.str("redirect_to"))
		return &mcpauth.AuthorizationResult{Code: cb.Query().Get("code"), State: cb.Query().Get("state"), Iss: cb.Query().Get("iss")}, nil
	}
	first := true
	h, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		ClientIDMetadataDocumentConfig: &mcpauth.ClientIDMetadataDocumentConfig{URL: clientID},
		RedirectURL:                    "http://127.0.0.1/callback",
		AuthorizationCodeFetcher:       browser,
		ScopeFilter: func(discovered []string) []string { // start with list_sites only, to provoke a step-up
			if first {
				first = false
				return []string{"sites:read"}
			}
			return discovered
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "1"}, nil)
	cs, err := c.Connect(s.ctx, &mcp.StreamableClientTransport{Endpoint: s.base + "/mcp", OAuthHandler: h, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect with OAuth: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if rounds.Load() != 1 || lastScope != "sites:read" {
		t.Errorf("first authorization: rounds %d scope %q", rounds.Load(), lastScope)
	}

	// tools/list: the analyst's role covers every tool, so query stays listed although the grant lacks stats:read.
	tl, err := cs.ListTools(s.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tl.Tools {
		names = append(names, tool.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "query") || !strings.Contains(strings.Join(names, ","), "list_sites") {
		t.Errorf("tools = %v", names)
	}
	if res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "list_sites", Arguments: map[string]any{}}); err != nil || res.IsError {
		t.Fatalf("list_sites = %+v, %v", res, err)
	}

	// The sites:read token gets 403 insufficient_scope for query (checked raw, then through the SDK's step-up).
	ts, _ := h.TokenSource(s.ctx)
	tok, _ := ts.Token()
	r = s.do(cred{bearer: tok.AccessToken}, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/call",
		"params": map[string]any{"name": "query", "arguments": map[string]any{}}}, "Accept: application/json, text/event-stream")
	ch, _ = oauthex.ParseWWWAuthenticate(r.header.Values("WWW-Authenticate"))
	if r.code != 403 || len(ch) != 1 || ch[0].Params["error"] != "insufficient_scope" || ch[0].Params["scope"] != "stats:read" ||
		ch[0].Params["resource_metadata"] != s.base+"/.well-known/oauth-protected-resource/mcp" {
		t.Errorf("query with sites:read = %d %+v", r.code, ch)
	}
	q := map[string]any{"site_ids": []int64{siteA}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}, "dimensions": []string{"page"}}
	res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "query", Arguments: q})
	if err != nil || res.IsError {
		t.Fatalf("query after step-up = %+v, %v", res, err)
	}
	if rounds.Load() != 2 || !strings.Contains(lastScope, "stats:read") || !strings.Contains(lastScope, "sites:read") {
		t.Errorf("step-up: rounds %d scope %q (want the union)", rounds.Load(), lastScope)
	}
	if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, "<untrusted-data>") {
		t.Errorf("query text lacks the untrusted-data block: %s", text)
	}

	// Connected apps: both grants are listed; disconnecting one kills its token on the next request.
	g := s.must(200, s.do(sess, http.MethodGet, "/api/v1/me/oauth-grants", nil))
	grants := g.body["grants"].([]any)
	if len(grants) != 2 || grants[0].(map[string]any)["client_name"] != "E2E Agent" || grants[0].(map[string]any)["client_host"] != "127.0.0.1" {
		t.Fatalf("grants = %s", g.raw)
	}
	s.must(401, s.do(cred{bearer: tok.AccessToken}, http.MethodGet, "/api/v1/sites", nil)) // an /mcp token is not valid at /api/v1
	// What a connected app may do over MCP can be narrowed afterwards (MCP concept §6.3).
	gp := fmt.Sprintf("/api/v1/me/oauth-grants/%v", grants[1].(map[string]any)["id"])
	s.must(422, s.do(sess, http.MethodPatch, gp, map[string]any{"restrictions": map[string]any{"toolsets": []string{"admin"}}}))
	s.must(404, s.do(sess, http.MethodPatch, "/api/v1/me/oauth-grants/999999", map[string]any{"restrictions": map[string]any{}}))
	s.must(204, s.do(sess, http.MethodPatch, gp, map[string]any{"restrictions": map[string]any{"toolsets": []string{"insights", "reporting", "state"}, "max_range_days": 366}}))
	if g := s.must(200, s.do(sess, http.MethodGet, "/api/v1/me/oauth-grants", nil)); fmt.Sprint(g.body["grants"].([]any)[1].(map[string]any)["restrictions"]) !=
		"map[max_range_days:366 toolsets:[insights reporting state]]" {
		t.Errorf("grant restrictions = %s", g.raw)
	}
	s.must(204, s.do(sess, http.MethodDelete, fmt.Sprintf("/api/v1/me/oauth-grants/%v", grants[0].(map[string]any)["id"]), nil))
	s.must(401, s.do(cred{bearer: tok.AccessToken}, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}))

	// A password reset revokes recent grants (§5.4): the step-up token stops working.
	ts2, err := h.TokenSource(s.ctx) // the step-up grant
	if err != nil {
		t.Fatal(err)
	}
	tok2, _ := ts2.Token()
	mcpList := func(bearer string) int {
		return s.do(cred{bearer: bearer}, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
			"Accept: application/json, text/event-stream").code
	}
	if code := mcpList(tok2.AccessToken); code != 200 {
		t.Fatalf("step-up token before reset = %d", code)
	}
	link, _, err := s.svc.RecoveryLink(s.ctx, ana.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.must(204, s.do(anon, http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": link, "password": pw + "!"}))
	if code := mcpList(tok2.AccessToken); code != 401 {
		t.Errorf("token after password reset = %d, want 401", code)
	}
}

// TestOAuthMCPReadOnly: the OAuth flow against /mcp/readonly with the go-sdk client: 401 → the endpoint's own resource
// metadata (its resource is the URL the client connects to, RFC 9728 §3.3) → CIMD client → PKCE with the resource
// {base}/mcp/readonly → consent → token. The client lists only read tools, although the org's MCP policy and the
// owner's role allow changes, and calls one; the token's audience is /mcp, so it works there too, with every tool.
func TestOAuthMCPReadOnly(t *testing.T) {
	docs := http.NewServeMux()
	cimd := httptest.NewTLSServer(docs)
	t.Cleanup(cimd.Close)
	clientID := cimd.URL + "/client.json"
	docs.HandleFunc("GET /client.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Read-only Agent","redirect_uris":["http://127.0.0.1/callback"],
			"grant_types":["authorization_code","refresh_token"],"token_endpoint_auth_method":"none"}`, clientID)
	})
	testOAuthDeps = func(d *oauth.Deps) { d.CIMDClient = cimd.Client() }
	t.Cleanup(func() { testOAuthDeps = nil })

	s := startStack(t)
	anon := cred{}
	setupTok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(anon, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": setupTok,
		"email": "admin@a.example", "password": pw, "name": "Ada", "org_name": "Org A", "site_name": "Site A", "domain": "a.example",
		"timezone": "Europe/Berlin"}))
	orgA := uint32(r.body["org_ids"].([]any)[0].(float64))
	owner := cred{cookie: s.login("admin@a.example")}
	policyPath := fmt.Sprintf("/api/v1/orgs/%d/policies", orgA)
	pol := s.must(http.StatusOK, s.do(owner, http.MethodGet, policyPath, nil)).body
	pol["mcp_scope_ceiling"] = []string{"stats:read", "config:write"} // changes over MCP allowed: /mcp lists write tools
	s.must(http.StatusOK, s.do(owner, http.MethodPut, policyPath, pol))

	r = s.do(anon, http.MethodPost, "/mcp/readonly", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	ch, _ := oauthex.ParseWWWAuthenticate(r.header.Values("WWW-Authenticate"))
	if r.code != 401 || len(ch) != 1 || ch[0].Params["resource_metadata"] != s.base+"/.well-known/oauth-protected-resource/mcp/readonly" {
		t.Fatalf("unauthenticated /mcp/readonly = %d %+v", r.code, ch)
	}
	if _, err := oauthex.GetProtectedResourceMetadata(s.ctx, ch[0].Params["resource_metadata"], s.base+"/mcp/readonly", nil); err != nil {
		t.Errorf("/mcp/readonly resource metadata: %v", err) // else clients fall back to guessing the authorization server
	}

	var resources []string // the resource parameter of the authorization request
	browser := func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
		u, _ := url.Parse(args.URL)
		resources = append(resources, u.Query().Get("resource"))
		res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Get(args.URL)
		if err != nil {
			return nil, err
		}
		res.Body.Close()
		loc, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusFound || loc.Path != "/oauth/consent" {
			return nil, fmt.Errorf("authorize = %d %s", res.StatusCode, loc)
		}
		dec := s.must(200, s.do(owner, http.MethodPost, "/oauth/authorize/decision", map[string]any{
			"request": loc.RawQuery, "approve": true, "org_id": orgA, "scopes": []string{"stats:read"}}))
		cb, _ := url.Parse(dec.str("redirect_to"))
		return &mcpauth.AuthorizationResult{Code: cb.Query().Get("code"), State: cb.Query().Get("state"), Iss: cb.Query().Get("iss")}, nil
	}
	h, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		ClientIDMetadataDocumentConfig: &mcpauth.ClientIDMetadataDocumentConfig{URL: clientID},
		RedirectURL:                    "http://127.0.0.1/callback",
		AuthorizationCodeFetcher:       browser,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "readonly", Version: "1"}, nil)
	cs, err := c.Connect(s.ctx, &mcp.StreamableClientTransport{Endpoint: s.base + "/mcp/readonly", OAuthHandler: h, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("connect to /mcp/readonly with OAuth: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if len(resources) != 1 || resources[0] != s.base+"/mcp/readonly" {
		t.Errorf("authorization resource = %v", resources)
	}

	names := func(cs *mcp.ClientSession) []string {
		t.Helper()
		tl, err := cs.ListTools(s.ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tool := range tl.Tools {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				out = append(out, "write:"+tool.Name)
			} else {
				out = append(out, tool.Name)
			}
		}
		return out
	}
	// The read tools of the registry as this owner sees them: /mcp with a personal token that could write, minus the
	// write tools. /mcp/readonly must list exactly these.
	pat := s.must(http.StatusCreated, s.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "ref",
		"scopes": []string{"stats:read", "config:write"}})).str("token")
	ref, err := mcp.NewClient(&mcp.Implementation{Name: "ref", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
		Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{pat}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("personal token on /mcp: %v", err)
	}
	t.Cleanup(func() { _ = ref.Close() })
	all := names(ref)
	readTools := slices.DeleteFunc(slices.Clone(all), func(n string) bool { return strings.HasPrefix(n, "write:") })
	if len(readTools) == len(all) || !slices.Contains(all, "write:create_annotation") || !slices.Contains(readTools, "list_sites") {
		t.Fatalf("/mcp tools of a writing token = %v", all)
	}
	slices.Sort(readTools)
	ro := names(cs)
	if slices.Sort(ro); !slices.Equal(ro, readTools) {
		t.Errorf("/mcp/readonly tools = %v, want the read tools %v", ro, readTools)
	}
	if res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "list_sites", Arguments: map[string]any{}}); err != nil || res.IsError {
		t.Fatalf("list_sites on /mcp/readonly = %+v, %v", res, err)
	}
	if res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "create_annotation", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Errorf("create_annotation on /mcp/readonly = %+v", res)
	}

	// Same audience: the token works on /mcp too, but the consent was for /mcp/readonly, so the grant itself is
	// read-only (write_mode read) and /mcp lists the read tools only.
	ts, err := h.TokenSource(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token()
	if err != nil {
		t.Fatal(err)
	}
	full, err := mcp.NewClient(&mcp.Implementation{Name: "full", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
		Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok.AccessToken}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("readonly token on /mcp: %v", err)
	}
	t.Cleanup(func() { _ = full.Close() })
	got := names(full)
	if slices.Sort(got); !slices.Equal(got, readTools) {
		t.Errorf("/mcp tools with the readonly consent's token = %v, want the read tools", got)
	}
}
