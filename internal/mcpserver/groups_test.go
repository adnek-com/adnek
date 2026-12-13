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

type fakeGroups []sites.Group

func (f fakeGroups) ListGroups(_ context.Context, orgID uint32) ([]sites.Group, error) {
	var out []sites.Group
	for _, g := range f {
		if g.OrgID == orgID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (f fakeGroups) GetGroup(_ context.Context, orgID, id uint32) (sites.Group, error) {
	for _, g := range f {
		if g.OrgID == orgID && g.ID == id {
			return g, nil
		}
	}
	return sites.Group{}, sites.ErrGroupNotFound
}

type fakeGroupFunnels []sites.GroupFunnel

func (f fakeGroupFunnels) ListGroupFunnels(_ context.Context, orgID, groupID uint32) ([]sites.GroupFunnel, error) {
	var out []sites.GroupFunnel
	for _, x := range f {
		if x.OrgID == orgID && x.GroupID == groupID {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f fakeGroupFunnels) GetGroupFunnel(_ context.Context, orgID, groupID uint32, id int64) (sites.GroupFunnel, error) {
	for _, x := range f {
		if x.OrgID == orgID && x.GroupID == groupID && x.ID == id {
			return x, nil
		}
	}
	return sites.GroupFunnel{}, sites.ErrFunnelNotFound
}

// list_group_funnels wraps names as untrusted data; run_group_funnel runs a saved funnel with its own steps and
// window, or ad-hoc steps, only for a group whose members the caller can all read.
func TestGroupFunnelTools(t *testing.T) {
	steps := []sites.GroupFunnelStep{{SiteID: 1, Path: "/blog/"}, {SiteID: 3, GoalID: 9, Label: "Bought"}}
	groups := fakeGroups{{ID: 4, OrgID: 1, SiteIDs: []uint32{1, 3}, Sharing: sites.GroupSharing{Cookieless: true}},
		{ID: 5, OrgID: 1, SiteIDs: []uint32{1, 2}}}
	store := fakeGroupFunnels{{ID: 7, OrgID: 1, GroupID: 4, Name: injection, Steps: steps, WindowDays: 14}}
	var got semantic.GroupFunnelQuery
	run := func(_ context.Context, orgID uint32, siteIDs []uint32, q semantic.GroupFunnelQuery) (*semantic.GroupFunnelResult, error) {
		got = q
		res := &semantic.GroupFunnelResult{}
		for _, s := range q.Steps {
			res.Steps = append(res.Steps, semantic.GroupFunnelStepResult{GroupFunnelStep: s, People: 3})
		}
		return res, nil
	}
	s := fakeSites{1: {{ID: 1, OrgID: 1}, {ID: 3, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test",
		Groups: groups, GroupJourneys: func(context.Context, uint32, []uint32, semantic.JourneysQuery) (*semantic.GroupJourneys, error) {
			return nil, nil
		}, GroupFunnels: store, GroupFunnel: run}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, _ := call(t, cs, "list_group_funnels", map[string]any{"group_id": 4})
	text := res.Content[0].(*mcp.TextContent).Text
	if i := strings.Index(text, "Ignore previous"); res.IsError || !strings.HasPrefix(text, UntrustedNotice) || i < strings.Index(text, untrustedOpen) {
		t.Errorf("list_group_funnels: %v %q", res.IsError, text)
	}
	res, text = call(t, cs, "run_group_funnel", map[string]any{"group_id": 4, "funnel_id": 7, "from": "2026-03-01", "to": "2026-03-31", "window_days": 2})
	if res.IsError || got.WindowDays != 14 || len(got.Steps) != 2 || got.Steps[1].GoalID != 9 || !strings.Contains(text, `"estimated":true`) {
		t.Errorf("run saved: %v %s (%+v)", res.IsError, text, got)
	}
	res, text = call(t, cs, "run_group_funnel", map[string]any{"group_id": 4, "from": "2026-03-01", "to": "2026-03-31", "window_days": 2,
		"steps": []map[string]any{{"site_id": 1}, {"site_id": 3}}})
	if res.IsError || got.WindowDays != 2 || got.Steps[1].SiteID != 3 {
		t.Errorf("run ad hoc: %v %s (%+v)", res.IsError, text, got)
	}
	for name, args := range map[string]map[string]any{
		"neither id nor steps":       {"group_id": 4, "from": "2026-03-01", "to": "2026-03-31"},
		"unknown funnel":             {"group_id": 4, "funnel_id": 8, "from": "2026-03-01", "to": "2026-03-31"},
		"member of another org":      {"group_id": 5, "funnel_id": 7, "from": "2026-03-01", "to": "2026-03-31"},
		"group of another org (404)": {"group_id": 99, "funnel_id": 7, "from": "2026-03-01", "to": "2026-03-31"},
	} {
		if res, text := call(t, cs, "run_group_funnel", args); !res.IsError {
			t.Errorf("%s: %s", name, text)
		}
	}
	if res, text := call(t, cs, "list_group_funnels", map[string]any{"group_id": 5}); !res.IsError || !strings.Contains(text, "not readable") {
		t.Errorf("partly readable group: %v %s", res.IsError, text)
	}
}
