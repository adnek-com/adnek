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

// get_retention runs on a website with its time zone and on a group's members, joining people only with the org's
// setting for that kind of id; foreign sites fail.
func TestGetRetention(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin"}, {ID: 3, OrgID: 1}, {ID: 9, OrgID: 1, Kind: sites.KindGroup}},
		2: {{ID: 2, OrgID: 2}}}
	var gotScope semantic.Scope
	var gotQ semantic.RetentionQuery
	ret := func(_ context.Context, sc semantic.Scope, q semantic.RetentionQuery) (*semantic.RetentionResult, error) {
		gotScope, gotQ = sc, q
		return &semantic.RetentionResult{By: q.By, People: 7, Cohorts: []semantic.RetentionCohort{}, Average: []semantic.RetentionCell{}}, nil
	}
	for _, setting := range []fakeCrossSite{{Consented: true}, {UserIDs: true}} {
		srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test",
			Explore: &groupExplore{}, CrossSite: setting, Retention: ret}))
		cs := connect(t, srv.URL, "org1")
		res, text := call(t, cs, "get_retention", map[string]any{"site_id": 1, "from": "2026-10-01", "to": "2026-11-30",
			"granularity": "week", "entry": map[string]any{"type": "event_name", "value": "workout"}})
		if res.IsError || gotQ.Timezone != "Europe/Berlin" || gotQ.Entry.Value != "workout" || gotQ.PerSite ||
			!slices.Equal(gotScope.SiteIDs, []uint32{1}) || !strings.Contains(text, `"people":7`) {
			t.Errorf("website (%+v): %v %s %+v %+v", setting, res.IsError, text, gotQ, gotScope)
		}
		for _, by := range []string{"visitor", "user"} {
			res, text = call(t, cs, "get_retention", map[string]any{"site_id": 9, "from": "2026-10-01", "to": "2026-11-30", "by": by})
			joined := by == "visitor" && setting.Consented || by == "user" && setting.UserIDs
			if res.IsError || !slices.Equal(gotScope.SiteIDs, []uint32{1, 3}) || gotScope.VisitorLevel || gotQ.PerSite == joined {
				t.Errorf("group by %s (%+v): %v %s %+v", by, setting, res.IsError, text, gotQ)
			}
		}
		if res, text := call(t, cs, "get_retention", map[string]any{"site_id": 2, "from": "2026-10-01", "to": "2026-11-30"}); !res.IsError {
			t.Errorf("foreign site: %s", text)
		}
		srv.Close()
	}
}
