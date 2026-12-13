package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestBotTools(t *testing.T) {
	var gotBots semantic.BotsQuery
	bots := func(_ context.Context, orgID, siteID uint32, q semantic.BotsQuery) (*semantic.BotsReport, error) {
		gotBots = q
		return &semantic.BotsReport{Hits: 2, TopBots: []semantic.BotFigures{{Bot: "GPTBot\u202e", Category: "ai", Hits: 2}},
			TopPages: []semantic.BotPage{{Path: injection, Hits: 2}}}, nil
	}
	ai := func(_ context.Context, orgID, siteID uint32, q semantic.AITrafficQuery) (*semantic.AITrafficReport, error) {
		return &semantic.AITrafficReport{Referrals: semantic.AITrafficGroup{Total: 4, Sources: []semantic.AISource{{Name: "chatgpt.com", Count: 4}}}}, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 4, OrgID: 1, Kind: sites.KindGroup}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Bots: bots, AITraffic: ai}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "get_bots",
		Arguments: map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31", "category": "ai"}})
	if err != nil || res.IsError {
		t.Fatalf("get_bots = %v, %v", res, err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !strings.HasPrefix(text, UntrustedNotice) || strings.Contains(text, "\u202e") || gotBots.Category != "ai" || gotBots.Timezone != "Europe/Berlin" {
		t.Errorf("get_bots: %q, query %+v", text, gotBots)
	}
	if res, text := call(t, cs, "get_ai_traffic", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"}); res.IsError ||
		!strings.Contains(text, "chatgpt.com") {
		t.Errorf("get_ai_traffic: %s", text)
	}
	if res, _ := call(t, cs, "get_bots", map[string]any{"site_id": 2, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError {
		t.Error("foreign site answered")
	}
	if res, text := call(t, cs, "get_ai_traffic", map[string]any{"site_id": 4, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError ||
		!strings.Contains(text, "per website") {
		t.Errorf("group: %s", text)
	}
}
