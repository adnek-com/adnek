//go:build integration

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestAgentOAuthClientMCP: an agent's OAuth client over the real stack: created in the API (secret shown once), a
// client_credentials token from /oauth/token, the MCP endpoint with it (an MCP SDK client), refused on the REST API,
// rotated and revoked in the API.
func TestAgentOAuthClientMCP(t *testing.T) {
	s := startStack(t)
	anon := cred{}
	setupTok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(anon, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": setupTok,
		"email": "admin@a.example", "password": pw, "name": "Ada", "org_name": "Org A", "site_name": "Site A", "domain": "a.example",
		"timezone": "Europe/Berlin"}))
	org := uint32(r.body["org_ids"].([]any)[0].(float64))
	owner := cred{cookie: s.login("admin@a.example")}
	sup := s.member("hermes-sup@a.example", org, "analyst")
	sp := fmt.Sprintf("/api/v1/orgs/%d/service-accounts", org)
	sa := s.must(http.StatusCreated, s.do(owner, http.MethodPost, sp, map[string]any{"name": "Hermes", "kind": "agent", "role": "analyst",
		"supervisor_user_id": sup.ID})).num("id")
	tokens := fmt.Sprintf("%s/%d/tokens", sp, sa)
	c := s.must(http.StatusCreated, s.do(owner, http.MethodPost, tokens, map[string]any{"name": "hermes", "scopes": []string{"stats:read"},
		"oauth_client": map[string]any{}}))
	clientID, secret := c.str("client_id"), c.str("client_secret")
	if clientID == "" || secret == "" || c.str("token") != "" || c.str("oauth_client_id") != clientID || c.str("client_auth") != "client_secret" {
		t.Fatalf("created client = %s", c.raw)
	}

	var meta map[string]any
	res, err := http.Get(s.base + "/.well-known/oauth-authorization-server")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(res.Body).Decode(&meta)
	res.Body.Close()
	var grants []string
	for _, g := range meta["grant_types_supported"].([]any) {
		grants = append(grants, g.(string))
	}
	if !slices.Contains(grants, "client_credentials") || !slices.Contains(grants, "urn:ietf:params:oauth:grant-type:jwt-bearer") {
		t.Fatalf("grant_types_supported = %v", grants)
	}

	token := func(secret string) (int, map[string]any) {
		res, err := http.PostForm(s.base+"/oauth/token", url.Values{"grant_type": {"client_credentials"}, "client_id": {clientID},
			"client_secret": {secret}, "resource": {s.base + "/mcp"}})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(res.Body).Decode(&m)
		return res.StatusCode, m
	}
	code, m := token(secret)
	if code != http.StatusOK {
		t.Fatalf("client_credentials = %d %v", code, m)
	}
	at := m["access_token"].(string)
	connect := func(tok string) (*mcp.ClientSession, error) {
		return mcp.NewClient(&mcp.Implementation{Name: "hermes", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
			Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	}
	cs, err := connect(at)
	if err != nil {
		t.Fatalf("agent's OAuth token on /mcp: %v", err)
	}
	if res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: "list_sites", Arguments: map[string]any{}}); err != nil || res.IsError {
		t.Fatalf("list_sites = %+v, %v", res, err)
	}
	_ = cs.Close()
	if r := s.do(cred{bearer: at}, http.MethodGet, "/api/v1/me", nil); r.code != http.StatusUnauthorized {
		t.Errorf("agent's OAuth token on REST = %d %s", r.code, r.raw)
	}
	if r := s.do(cred{bearer: secret}, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); r.code != http.StatusUnauthorized {
		t.Errorf("client secret as a bearer token = %d", r.code)
	}

	// The org's token list shows the client by its client_id.
	list := s.must(http.StatusOK, s.do(owner, http.MethodGet, tokens, nil)).body["tokens"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["display"] != clientID {
		t.Fatalf("tokens = %v", list)
	}

	// Rotation: a new secret, the old one and its tokens are dead.
	tid := c.num("id")
	rot := s.must(http.StatusOK, s.do(owner, http.MethodPost, fmt.Sprintf("%s/%d/rotate", tokens, tid), map[string]any{}))
	if rot.str("client_id") != clientID || rot.str("client_secret") == "" || rot.str("client_secret") == secret {
		t.Fatalf("rotate = %s", rot.raw)
	}
	if _, err := connect(at); err == nil {
		t.Error("token issued before the rotation still works")
	}
	if code, _ := token(secret); code != http.StatusUnauthorized {
		t.Errorf("old secret = %d", code)
	}
	if code, _ := token(rot.str("client_secret")); code != http.StatusOK {
		t.Errorf("new secret = %d", code)
	}

	// Revocation in the API.
	s.must(http.StatusNoContent, s.do(owner, http.MethodDelete, fmt.Sprintf("%s/%d", tokens, tid), nil))
	if code, m := token(rot.str("client_secret")); code != http.StatusUnauthorized || m["error"] != "invalid_client" {
		t.Errorf("revoked client = %d %v", code, m)
	}
}
