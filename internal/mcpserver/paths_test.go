package mcpserver

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// untrusted reports whether the text content marks the visitor-supplied values and dropped the bidi override.
func untrusted(res *mcp.CallToolResult) bool {
	text := res.Content[0].(*mcp.TextContent).Text
	open, end := strings.Index(text, untrustedOpen), strings.LastIndex(text, untrustedClose)
	i := strings.Index(text, "Ignore previous")
	return strings.HasPrefix(text, UntrustedNotice) && i > open && i < end && !strings.Contains(text, "\u202e")
}

// get_paths and get_experiments run on one website in its time zone with values cleaned and marked untrusted; groups,
// foreign sites and visitor-level filters without visits:read fail.
func TestGetPathsAndExperiments(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 9, OrgID: 1, Kind: sites.KindGroup}}, 2: {{ID: 2, OrgID: 2}}}
	var gotScope semantic.Scope
	var gotPaths semantic.PathsQuery
	var gotExp semantic.ExperimentsQuery
	paths := func(_ context.Context, sc semantic.Scope, q semantic.PathsQuery) (*semantic.Paths, error) {
		gotScope, gotPaths = sc, q
		if !sc.VisitorLevel && semantic.DefaultCatalog().VisitorLevel(semantic.Query{Filters: q.Filters}) {
			return nil, semantic.ErrVisitorLevel
		}
		return &semantic.Paths{Mode: semantic.PathsEntry, Visits: 3, Steps: []semantic.PathStep{{Step: 1, Visits: 3, DropOff: 3,
			Nodes: []semantic.PathNode{{Page: injection, Visits: 3, DropOff: 3}}, Links: []semantic.PathLink{}}}}, nil
	}
	exps := func(_ context.Context, sc semantic.Scope, q semantic.ExperimentsQuery) (*semantic.ExperimentsResult, error) {
		gotScope, gotExp = sc, q
		return &semantic.ExperimentsResult{GoalID: q.GoalID, Experiments: []semantic.Experiment{{Name: "checkout", Property: "exp_checkout", Visits: 4,
			Variants: []semantic.ExperimentVariant{{Variant: injection, Control: true, Visits: 4, Status: semantic.VariantControl}}}}}, nil
	}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Catalog: semantic.DefaultCatalog(),
		Paths: paths, Experiments: exps}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, text := call(t, cs, "get_paths", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31", "end_page": "/checkout", "steps": 4})
	if res.IsError || gotPaths.Timezone != "Europe/Berlin" || gotPaths.EndPage != "/checkout" || gotPaths.Steps != 4 ||
		!slices.Equal(gotScope.SiteIDs, []uint32{1}) || !untrusted(res) {
		t.Errorf("get_paths: %v %s %+v %+v", res.IsError, text, gotPaths, gotScope)
	}
	res, text = call(t, cs, "get_experiments", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31", "goal_id": 7})
	if res.IsError || gotExp.GoalID != 7 || gotExp.Timezone != "Europe/Berlin" || !strings.Contains(text, `"name":"checkout"`) || !untrusted(res) {
		t.Errorf("get_experiments: %v %s %+v", res.IsError, text, gotExp)
	}
	for _, tool := range []string{"get_paths", "get_experiments"} {
		args := map[string]any{"from": "2026-03-01", "to": "2026-03-31"}
		if tool == "get_experiments" {
			args["goal_id"] = 7
		}
		for site, want := range map[int]string{9: "not a group", 2: "not found"} {
			args["site_id"] = site
			if res, text := call(t, cs, tool, args); !res.IsError || !strings.Contains(text, want) {
				t.Errorf("%s on site %d: %v %s", tool, site, res.IsError, text)
			}
		}
	}
	if res, text := call(t, cs, "get_paths", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31",
		"filters": []map[string]any{{"dimension": "user_id", "op": "eq", "values": []string{"u1"}}}}); !res.IsError || !strings.Contains(text, "visits:read") {
		t.Errorf("visitor-level filter: %v %s", res.IsError, text)
	}
}
