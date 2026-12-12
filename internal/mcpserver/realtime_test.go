package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
)

type fakeRealtime struct {
	gotOrg, gotSite uint32
	inject          bool // top page is a prompt-injection attempt
}

func (f *fakeRealtime) Realtime(_ context.Context, orgID, siteID uint32) (*semantic.Realtime, error) {
	f.gotOrg, f.gotSite = orgID, siteID
	page := "/"
	if f.inject {
		page = injection
	}
	return &semantic.Realtime{
		GeneratedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC), VisitorsNow: 7, VisitsNow: 8,
		Minutes: []semantic.RealtimeMinute{}, TopPages: []semantic.RealtimeRow{{Value: page, Visitors: 7}},
		TopCountries: []semantic.RealtimeRow{{Value: "DE", Visitors: 7}},
		TopChannels:  []semantic.RealtimeRow{}, Feed: []semantic.RealtimeAction{{Type: "pageview", Path: "/secret-feed"}},
	}, nil
}

func TestGetRealtime(t *testing.T) {
	rt := &fakeRealtime{}
	s := fakeSites{1: {{ID: 1, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Realtime: rt}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, text := call(t, cs, "get_realtime", map[string]any{"site_id": 1})
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); res.IsError || err != nil || out["visitors_now"] != 7.0 || rt.gotOrg != 1 || rt.gotSite != 1 {
		t.Fatalf("get_realtime = %v %s (%v)", res.IsError, text, err)
	}
	if _, ok := out["feed"]; ok || strings.Contains(text, "secret-feed") {
		t.Errorf("get_realtime must return aggregates only: %s", text)
	}

	if res, text = call(t, cs, "get_realtime", map[string]any{"site_id": 2}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}
	if res, text = call(t, connect(t, srv.URL, "ingest"), "get_realtime", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "stats:read") {
		t.Errorf("missing scope: isError=%v %s", res.IsError, text)
	}
}
