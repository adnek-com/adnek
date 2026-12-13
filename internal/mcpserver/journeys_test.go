package mcpserver

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// groupExplore resolves group 9 (members 1 and 3) and group 8 (members 1 and 2, site 2 of another org).
type groupExplore struct{ fakeExplore }

func (groupExplore) Groups(context.Context, uint32) (map[uint32][]uint32, error) {
	return map[uint32][]uint32{9: {1, 3}, 8: {1, 2}}, nil
}

func (g groupExplore) GroupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error) {
	all, _ := g.Groups(ctx, 0)
	out := map[uint32][]uint32{}
	for _, id := range ids {
		if m, ok := all[id]; ok {
			out[id] = m
		}
	}
	return out, nil
}

type fakeCrossSite sites.CrossSiteVisitors

func (f fakeCrossSite) OrgCrossSite(context.Context, uint32) (sites.OrgCrossSite, error) {
	return sites.OrgCrossSite{CrossSiteVisitors: sites.CrossSiteVisitors(f)}, nil
}

// get_journeys runs on a group's members with the org's setting; run_funnel on a group runs over the members and
// counts per site when the org shares no identity.
func TestGroupJourneysAndFunnels(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1}, {ID: 3, OrgID: 1}, {ID: 9, OrgID: 1, Kind: sites.KindGroup, Timezone: "Europe/Berlin"},
		{ID: 8, OrgID: 1, Kind: sites.KindGroup}}, 2: {{ID: 2, OrgID: 2}}}
	var gotIDs []uint32
	var gotTZ string
	journeys := func(_ context.Context, _ uint32, ids []uint32, q semantic.JourneysQuery) (*semantic.Journeys, error) {
		gotIDs, gotTZ = ids, q.Timezone
		return &semantic.Journeys{People: 5}, nil
	}
	var gotScope semantic.Scope
	var gotRun semantic.FunnelRun
	run := func(_ context.Context, sc semantic.Scope, _ sites.FunnelDefinition, q semantic.FunnelRun) (*semantic.FunnelResult, error) {
		gotScope, gotRun = sc, q
		return &semantic.FunnelResult{Unit: "visitors"}, nil
	}
	steps := []sites.FunnelStep{{Type: "path_equals", Value: "/", SiteID: 1}, {Type: "path_equals", Value: "/buy", SiteID: 3}}
	funnels := fakeFunnelStore{{ID: 5, OrgID: 1, SiteID: 9, Name: "Blog to shop",
		FunnelDefinition: sites.FunnelDefinition{Steps: steps, Mode: sites.FunnelAcrossVisits, WindowSeconds: 86400}}}
	for _, setting := range []fakeCrossSite{{Cookieless: true}, {}} {
		srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test",
			Explore: &groupExplore{}, CrossSite: setting, Journeys: journeys, Funnels: funnels, RunFunnel: run}))
		cs := connect(t, srv.URL, "org1")
		res, text := call(t, cs, "get_journeys", map[string]any{"site_id": 9, "from": "2026-03-01", "to": "2026-03-31"})
		on := setting.Cookieless
		if res.IsError || !slices.Equal(gotIDs, []uint32{1, 3}) || gotTZ != "Europe/Berlin" ||
			!strings.Contains(text, `"estimated":`+map[bool]string{true: "true", false: "false"}[on]) ||
			!strings.Contains(text, `"cross_site":`+map[bool]string{true: "true", false: "false"}[on]) {
			t.Errorf("get_journeys (%+v): %v %s %v", setting, res.IsError, text, gotIDs)
		}
		res, text = call(t, cs, "run_funnel", map[string]any{"site_id": 9, "funnel_id": 5, "from": "2026-03-01", "to": "2026-03-31"})
		if res.IsError || !slices.Equal(gotScope.SiteIDs, []uint32{1, 3}) || gotScope.VisitorLevel || gotRun.PerSite == on {
			t.Errorf("run_funnel on a group (%+v): %v %s (%+v %+v)", setting, res.IsError, text, gotScope, gotRun)
		}
		for name, args := range map[string]map[string]any{
			"a website":             {"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"},
			"member of another org": {"site_id": 8, "from": "2026-03-01", "to": "2026-03-31"},
			"group of another org":  {"site_id": 99, "from": "2026-03-01", "to": "2026-03-31"},
		} {
			if res, text := call(t, cs, "get_journeys", args); !res.IsError {
				t.Errorf("get_journeys %s: %s", name, text)
			}
		}
		srv.Close()
	}
}
