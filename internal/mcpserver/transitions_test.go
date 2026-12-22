package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
)

func TestGetTransitions(t *testing.T) {
	var got semantic.TransitionsQuery
	var gotOrg, gotSite uint32
	fn := func(_ context.Context, sc semantic.Scope, q semantic.TransitionsQuery) (*semantic.Transitions, error) {
		got, gotOrg, gotSite = q, sc.OrgID, sc.SiteIDs[0]
		return &semantic.Transitions{Page: q.Page, Pageviews: 4,
			Previous: []semantic.TransitionGroup{{Kind: "page", Count: 4, Share: 1, Items: []semantic.TransitionItem{{Value: injection, Count: 4, Share: 1}}}},
			Next:     []semantic.TransitionGroup{{Kind: "exit", Count: 4, Share: 1, Items: []semantic.TransitionItem{}, Others: 4, OthersCount: 1}},
		}, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Transitions: fn}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	args := map[string]any{"site_id": 1, "page": "/pricing", "from": "2026-03-01", "to": "2026-03-31", "limit": 500}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_transitions", Arguments: args})
	if err != nil || res.IsError {
		t.Fatalf("get_transitions = %v, %v", res, err)
	}
	if gotOrg != 1 || gotSite != 1 || got.Page != "/pricing" || got.Limit != maxTransitionItems || got.Timezone != "Europe/Berlin" {
		t.Errorf("engine got org %d site %d %+v", gotOrg, gotSite, got)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	open, end := strings.Index(text, untrustedOpen), strings.LastIndex(text, untrustedClose)
	if i := strings.Index(text, "Ignore previous"); !strings.HasPrefix(text, UntrustedNotice) || i < open || i > end || strings.Contains(text, "\u202e") {
		t.Errorf("text = %q", text)
	}
	var out semantic.Transitions
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil || out.Pageviews != 4 || len(out.Next) != 1 || out.Next[0].Kind != "exit" {
		t.Errorf("structured = %s", b)
	}

	if res, text := call(t, cs, "get_transitions", map[string]any{"site_id": 2, "page": "/", "from": "2026-03-01", "to": "2026-03-01"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}
	if res, text := call(t, connect(t, srv.URL, "ingest"), "get_transitions", map[string]any{"site_id": 1, "page": "/", "from": "2026-03-01", "to": "2026-03-01"}); !res.IsError || !strings.Contains(text, "stats:read") {
		t.Errorf("missing scope: isError=%v %s", res.IsError, text)
	}
}
