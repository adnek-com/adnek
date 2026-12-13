package mcpserver

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestToolsDocumented: every tool the server can register is named in the public API guide (docs/api-and-mcp.md),
// so the docs cannot fall behind the code again.
func TestToolsDocumented(t *testing.T) {
	o := Options{
		Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil),
		Realtime: struct{ RealtimeSource }{}, Goals: struct{ GoalStore }{}, Dimensions: struct{ DimensionStore }{},
		Segments: struct{ SegmentStore }{}, Funnels: struct{ FunnelStore }{}, Explore: &fakeExplore{},
		Transitions: func(context.Context, uint32, uint32, semantic.TransitionsQuery) (*semantic.Transitions, error) {
			return nil, nil
		},
		Exception: func(context.Context, uint32, uint32, string) (*semantic.ExceptionGroup, error) { return nil, nil },
		RunFunnel: func(context.Context, semantic.Scope, sites.FunnelDefinition, semantic.FunnelRun) (*semantic.FunnelResult, error) {
			return nil, nil
		},
		Journeys: func(context.Context, uint32, []uint32, semantic.JourneysQuery) (*semantic.Journeys, error) {
			return nil, nil
		},
		Heatmap: func(context.Context, uint32, uint32, semantic.HeatmapQuery) (*semantic.Heatmap, error) {
			return nil, nil
		},
		Bots: func(context.Context, uint32, uint32, semantic.BotsQuery) (*semantic.BotsReport, error) {
			return nil, nil
		},
		AITraffic: func(context.Context, uint32, uint32, semantic.AITrafficQuery) (*semantic.AITrafficReport, error) {
			return nil, nil
		},
		Forms: func(context.Context, uint32, uint32, semantic.FormsQuery) (*semantic.FormsReport, error) {
			return nil, nil
		},
		Media: func(context.Context, uint32, uint32, semantic.MediaQuery) (*semantic.MediaReport, error) {
			return nil, nil
		},
	}
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	tl, err := connect(t, srv.URL, "pat-on").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Tools) < 17 {
		t.Fatalf("only %d tools registered; is an option missing in this test?", len(tl.Tools))
	}
	for _, doc := range []string{"../../docs/api-and-mcp.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tl.Tools {
			if !strings.Contains(string(b), "`"+tool.Name+"`") {
				t.Errorf("%s does not document the MCP tool `%s`", doc, tool.Name)
			}
		}
	}
}
