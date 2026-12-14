package mcpserver

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// registeredTools lists every tool the server can register (each option set).
func registeredTools(t *testing.T) []string {
	t.Helper()
	o := Options{
		Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{},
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
		ErrorGroups: func(context.Context, uint32, uint32, semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
			return nil, nil
		},
		PropKeys: func(context.Context, semantic.Scope, uint32, string) ([]semantic.PropKey, error) { return nil, nil },
		Retention: func(context.Context, semantic.Scope, semantic.RetentionQuery) (*semantic.RetentionResult, error) {
			return nil, nil
		},
		Attribution: func(context.Context, uint32, []uint32, semantic.AttributionQuery) (*semantic.Attribution, error) {
			return nil, nil
		},
		Paths: func(context.Context, semantic.Scope, semantic.PathsQuery) (*semantic.Paths, error) { return nil, nil },
		Experiments: func(context.Context, semantic.Scope, semantic.ExperimentsQuery) (*semantic.ExperimentsResult, error) {
			return nil, nil
		},
		Orders: func(context.Context, uint32, uint32, semantic.OrdersQuery) ([]semantic.Order, error) { return nil, nil },
		Subscriptions: func(context.Context, uint32, uint32, semantic.SubscriptionsQuery) (*semantic.SubscriptionsReport, error) {
			return nil, nil
		},
		Recordings: struct{ RecordingLister }{}, Visits: struct{ api.VisitLog }{},
		Dashboards: struct{ DashboardStore }{}, Notify: struct{ NotifyStore }{},
	}
	// In memory, without a principal: tools/list is not filtered by role (filterTools).
	st, ct := mcp.NewInMemoryTransports()
	if _, err := newServer(o).Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Tools) < 17 {
		t.Fatalf("only %d tools registered; is an option missing in this test?", len(tl.Tools))
	}
	names := make([]string, len(tl.Tools))
	for i, tool := range tl.Tools {
		names[i] = tool.Name
	}
	return names
}

// TestToolsDocumented: every tool the server can register is named in the public API guide (docs/api-and-mcp.md),
// so the docs cannot fall behind the code again.
func TestToolsDocumented(t *testing.T) {
	tools := registeredTools(t)
	for _, doc := range []string{"../../docs/api-and-mcp.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools {
			if !strings.Contains(string(b), "`"+tool+"`") {
				t.Errorf("%s does not document the MCP tool `%s`", doc, tool)
			}
		}
	}
}
