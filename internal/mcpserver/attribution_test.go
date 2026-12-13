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

type fakeRules []sites.ChannelRule

func (f fakeRules) ChannelRules(context.Context, uint32) ([]sites.ChannelRule, error) { return f, nil }

// get_attribution runs on the site (a group: its members) in the site's time zone; get_catalog describes the org's
// custom channel rules.
func TestAttributionTool(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 3, OrgID: 1}, {ID: 9, OrgID: 1, Kind: sites.KindGroup}},
		2: {{ID: 2, OrgID: 2}}}
	var gotIDs []uint32
	var gotQ semantic.AttributionQuery
	attr := func(_ context.Context, _ uint32, ids []uint32, q semantic.AttributionQuery) (*semantic.Attribution, error) {
		gotIDs, gotQ = ids, q
		return &semantic.Attribution{Model: q.Model, Conversions: 3, Rows: []semantic.AttributionRow{{Value: "search", Conversions: 3}}}, nil
	}
	rules := fakeRules{{Name: "Influencer", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "influencer"}}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test",
		Explore: &groupExplore{}, Attribution: attr, ChannelRules: rules}))
	defer srv.Close()
	cs := connect(t, srv.URL, "org1")
	res, text := call(t, cs, "get_attribution", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31", "model": "linear"})
	if res.IsError || !slices.Equal(gotIDs, []uint32{1}) || gotQ.Timezone != "Europe/Berlin" || gotQ.Model != "linear" || !strings.Contains(text, `"value":"search"`) {
		t.Errorf("get_attribution: %v %s (%v %+v)", res.IsError, text, gotIDs, gotQ)
	}
	if res, text := call(t, cs, "get_attribution", map[string]any{"site_id": 9, "from": "2026-03-01", "to": "2026-03-31"}); res.IsError || !slices.Equal(gotIDs, []uint32{1, 3}) {
		t.Errorf("get_attribution on a group: %v %s %v", res.IsError, text, gotIDs)
	}
	if res, text := call(t, cs, "get_attribution", map[string]any{"site_id": 2, "from": "2026-03-01", "to": "2026-03-31"}); !res.IsError {
		t.Errorf("get_attribution on another org's site: %s", text)
	}
	if _, text := call(t, cs, "get_catalog", map[string]any{}); !strings.Contains(text, `utm_medium eq \"influencer\"`) {
		t.Errorf("get_catalog lacks the rules: %.300s", text)
	}
}
