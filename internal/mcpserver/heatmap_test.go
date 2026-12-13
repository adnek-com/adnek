package mcpserver

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
)

func TestGetHeatmap(t *testing.T) {
	var got semantic.HeatmapQuery
	fn := func(_ context.Context, _, _ uint32, q semantic.HeatmapQuery) (*semantic.Heatmap, error) {
		got = q
		return &semantic.Heatmap{URL: "https://a.example/", Device: "desktop", Views: 10, Clicks: 4,
			Pages:    []semantic.HeatmapPage{{URL: "https://a.example/", Views: 10, Clicks: 4}},
			Elements: []semantic.HeatmapElement{{Selector: injection, Clicks: 4, Share: 1}},
			Scroll:   []semantic.HeatmapReach{{Depth: 10, Views: 10, Share: 1}},
			Points:   []semantic.HeatmapPoint{{Selector: "a", N: 4}}}, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}}, 2: {{ID: 2, OrgID: 1, Kind: "app"}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Heatmap: fn}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, text := call(t, cs, "get_heatmap", map[string]any{"site_id": 1, "device": "mobile", "from": "2026-03-01", "to": "2026-03-31"})
	if res.IsError || got.Type != "scroll" || got.Device != "mobile" || got.Timezone != "Europe/Berlin" {
		t.Fatalf("get_heatmap: %v %s, engine got %+v", res.IsError, text, got)
	}
	if strings.Contains(text, `"points"`) {
		t.Errorf("points for a model: %s", text)
	}
	if c := res.Content[0].(*mcp.TextContent).Text; !strings.HasPrefix(c, UntrustedNotice) || !strings.Contains(c, untrustedOpen) {
		t.Errorf("selectors are not marked untrusted: %q", c)
	}
	if res, text := call(t, cs, "get_heatmap", map[string]any{"site_id": 2, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError || !strings.Contains(text, "per website") {
		t.Errorf("app: isError=%v %s", res.IsError, text)
	}
}
