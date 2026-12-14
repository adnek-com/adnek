//go:build integration

package app

import (
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
