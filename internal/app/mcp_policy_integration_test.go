//go:build integration

package app

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mcpserver"
)

// mcpPolicyEndToEnd extends TestIAMEndToEnd: mcp_enabled binds personal and service tokens on /mcp, not only OAuth
// grants (MCP concept bug 1). owner is a fresh owner session, pol the org's policy as GET returns it.
func mcpPolicyEndToEnd(t *testing.T, s *stack, owner, pat, sat cred, policyPath string, pol map[string]any) {
	t.Helper()
	list := func(tok string) error {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "policy", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
			Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
		if err != nil {
			return err
		}
		defer func() { _ = cs.Close() }()
		_, err = cs.ListTools(s.ctx, nil)
		return err
	}
	for name, c := range map[string]cred{"personal token": pat, "service token": sat} {
		if err := list(c.bearer); err != nil {
			t.Errorf("%s on /mcp with MCP on: %v", name, err)
		}
	}
	pol["mcp_enabled"] = false
	s.must(http.StatusOK, s.do(owner, http.MethodPut, policyPath, pol))
	for name, c := range map[string]cred{"personal token": pat, "service token": sat} {
		if err := list(c.bearer); err == nil {
			t.Errorf("%s on /mcp with MCP off: allowed", name)
		}
		if r := s.do(c, http.MethodPost, "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
			"Accept: application/json, text/event-stream"); r.code != http.StatusForbidden {
			t.Errorf("%s on /mcp with MCP off = %d %s", name, r.code, r.raw)
		}
	}
	pol["mcp_enabled"] = true
	s.must(http.StatusOK, s.do(owner, http.MethodPut, policyPath, pol))
}

// agentSupervisionEndToEnd extends TestIAMEndToEnd: an agent whose supervisor no longer answers for it is refused on
// /mcp and over stdio (REST: internal/api TestAgentsAndAIAccess) until it gets a supervisor again. owner is a fresh
// owner session of org.
func agentSupervisionEndToEnd(t *testing.T, s *stack, owner cred, org uint32) {
	t.Helper()
	sup := s.member("agent-sup@a.example", org, authz.RoleAnalyst)
	sp := fmt.Sprintf("/api/v1/orgs/%d/service-accounts", org)
	sa := s.must(http.StatusCreated, s.do(owner, http.MethodPost, sp, map[string]any{"name": "supervised", "kind": "agent", "role": "viewer",
		"supervisor_user_id": sup.ID})).num("id")
	tok := s.must(http.StatusCreated, s.do(owner, http.MethodPost, fmt.Sprintf("%s/%d/tokens", sp, sa),
		map[string]any{"name": "t", "scopes": []string{"stats:read"}})).str("token")
	list := func() error {
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
			Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
		if err != nil {
			return err
		}
		defer func() { _ = cs.Close() }()
		_, err = cs.ListTools(s.ctx, nil)
		return err
	}
	stdio := mcpserver.Options{Auth: auth.New(s.svc, nil)}
	if err := list(); err != nil {
		t.Fatalf("supervised agent on /mcp: %v", err)
	}
	if _, err := s.svc.VerifyToken(s.ctx, tok); err != nil { // what stdio checks
		t.Fatalf("supervised agent's token: %v", err)
	}
	s.exec(`DELETE FROM memberships WHERE user_id = $1`, sup.ID) // the supervisor leaves (any path, not only the API)
	if err := list(); err == nil {
		t.Error("unsupervised agent on /mcp: allowed")
	}
	if _, err := s.svc.VerifyToken(s.ctx, tok); !errors.Is(err, iam.ErrAgentUnsupervised) {
		t.Errorf("unsupervised agent's token: %v", err)
	}
	if err := mcpserver.ServeStdio(s.ctx, stdio, tok, &mcp.StdioTransport{}); !errors.Is(err, mcpserver.ErrAgentUnsupervised) {
		t.Errorf("unsupervised agent over stdio: %v", err)
	}
	if r := s.do(cred{bearer: tok}, http.MethodGet, "/api/v1/me", nil); r.code != http.StatusForbidden || r.str("type") != "agent_unsupervised" {
		t.Errorf("unsupervised agent on REST = %d %s", r.code, r.raw)
	}
	var ownerID int64
	if err := s.db.Pool.QueryRow(s.ctx, `SELECT created_by FROM service_accounts WHERE id = $1`, sa).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	s.must(http.StatusOK, s.do(owner, http.MethodPatch, fmt.Sprintf("%s/%d", sp, sa), map[string]any{"supervisor_user_id": ownerID}))
	if err := list(); err != nil {
		t.Errorf("agent with a new supervisor on /mcp: %v", err)
	}
	// Agents are MCP-only: the same valid token is refused on the REST API.
	if r := s.do(cred{bearer: tok}, http.MethodGet, "/api/v1/me", nil); r.code != http.StatusForbidden || r.str("type") != "agent_mcp_only" {
		t.Errorf("supervised agent on REST = %d %s", r.code, r.raw)
	}
}
