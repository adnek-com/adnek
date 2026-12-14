package mcpserver

import (
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdio: the env token is the caller (its org, its scopes); a wrong token fails at start.
func TestStdio(t *testing.T) {
	o := Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Site A"}}, 2: {{ID: 2, OrgID: 2, Name: "Site B"}}},
		Engine: &fakeEngine{}, Auth: testAuth, Version: "test"}
	if err := ServeStdio(t.Context(), o, "nope", &mcp.StdioTransport{}); !errors.Is(err, ErrStdioToken) {
		t.Fatalf("bad token: %v", err)
	}
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = ServeStdio(t.Context(), o, "org1", st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if res, text := call(t, cs, "list_sites", map[string]any{}); res.IsError || !strings.Contains(text, "Site A") || strings.Contains(text, "Site B") {
		t.Errorf("list_sites: %s", text)
	}
	if res, _ := call(t, cs, "query", map[string]any{"site_ids": []int{2}, "from": "2026-03-01", "to": "2026-03-01", "metrics": []string{"visitors"}}); !res.IsError {
		t.Error("other org's site: allowed")
	}
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(tl.Tools) == 0 {
		t.Fatalf("tools/list: %v", err)
	}
}
