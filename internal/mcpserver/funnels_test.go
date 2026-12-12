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

type fakeFunnelStore []sites.Funnel

func (f fakeFunnelStore) ListFunnelsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Funnel, error) {
	var out []sites.Funnel
	for _, x := range f {
		if x.OrgID == orgID && x.SiteID == siteID {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f fakeFunnelStore) GetFunnel(_ context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error) {
	for _, x := range f {
		if x.OrgID == orgID && x.SiteID == siteID && x.ID == id {
			return x, nil
		}
	}
	return sites.Funnel{}, sites.ErrFunnelNotFound
}

func TestFunnelTools(t *testing.T) {
	steps := []sites.FunnelStep{{Type: "path_equals", Value: "/"}, {Type: "path_equals", Value: "/signup"}}
	store := fakeFunnelStore{
		{ID: 5, OrgID: 1, SiteID: 1, Name: "Signup", FunnelDefinition: sites.FunnelDefinition{Steps: steps, Mode: "same_visit"}},
		{ID: 6, OrgID: 2, SiteID: 2, Name: "Theirs", FunnelDefinition: sites.FunnelDefinition{Steps: steps}},
	}
	var gotScope semantic.Scope
	var gotRun semantic.FunnelRun
	run := func(_ context.Context, s semantic.Scope, _ uint32, d sites.FunnelDefinition, q semantic.FunnelRun) (*semantic.FunnelResult, error) {
		gotScope, gotRun = s, q
		return &semantic.FunnelResult{Unit: "visits", FunnelFigures: semantic.FunnelFigures{Total: 9, Steps: []semantic.FunnelStepResult{{FunnelStep: d.Steps[0], Count: 4}}},
			Breakdown: []semantic.FunnelBreakdownRow{{Value: injection, Total: 9, Counts: []uint64{4, 1}}}}, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Funnels: store, RunFunnel: run}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	if res, text := call(t, cs, "list_funnels", map[string]any{"site_id": 1}); res.IsError || !strings.Contains(text, `"Signup"`) || strings.Contains(text, "Theirs") {
		t.Errorf("list_funnels: %v %s", res.IsError, text)
	}
	res, text := call(t, cs, "run_funnel", map[string]any{"site_id": 1, "funnel_id": 5, "from": "2026-03-01", "to": "2026-03-31", "breakdown": "channel"})
	if res.IsError || gotScope.OrgID != 1 || gotRun.Timezone != "Europe/Berlin" || gotRun.Breakdown != "channel" {
		t.Fatalf("run_funnel: %v %s (scope %+v run %+v)", res.IsError, text, gotScope, gotRun)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	open, end := strings.Index(text, untrustedOpen), strings.LastIndex(text, untrustedClose)
	if i := strings.Index(text, "Ignore previous"); !strings.HasPrefix(text, UntrustedNotice) || i < open || i > end || strings.Contains(text, "\u202e") {
		t.Errorf("text = %q", text)
	}
	if res, text := call(t, cs, "run_funnel", map[string]any{"site_id": 1, "funnel_id": 6, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign funnel: %v %s", res.IsError, text)
	}
	if res, text := call(t, cs, "run_funnel", map[string]any{"site_id": 2, "funnel_id": 6, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: %v %s", res.IsError, text)
	}
	if res, text := call(t, connect(t, srv.URL, "ingest"), "list_funnels", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "stats:read") {
		t.Errorf("missing scope: %v %s", res.IsError, text)
	}
}
