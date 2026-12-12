package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/sites"
)

type fakeGoals struct{}

func (fakeGoals) ListGoalsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Goal, error) {
	if orgID != 1 || siteID != 1 {
		return []sites.Goal{}, nil
	}
	return []sites.Goal{{ID: 5, OrgID: 1, SiteID: 1, Name: "Signup", MatchType: sites.MatchEventName, MatchValue: "signup"}}, nil
}

func TestListGoals(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: &fakeEngine{}, Auth: testAuth, Version: "test", Goals: fakeGoals{}}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tools.Tools, func(x *mcp.Tool) bool { return x.Name == "list_goals" })
	if i < 0 || !tools.Tools[i].Annotations.ReadOnlyHint {
		t.Fatal("list_goals missing or not read-only")
	}

	res, text := call(t, cs, "list_goals", map[string]any{"site_id": 1})
	var out struct {
		Goals []struct {
			ID      int64    `json:"id"`
			Name    string   `json:"name"`
			Metrics []string `json:"metrics"`
		} `json:"goals"`
	}
	if err := json.Unmarshal([]byte(text), &out); res.IsError || err != nil || len(out.Goals) != 1 || out.Goals[0].Name != "Signup" ||
		!slices.Equal(out.Goals[0].Metrics, []string{"goal:5:conversions", "goal:5:conversion_rate", "goal:5:revenue"}) {
		t.Fatalf("list_goals = %v %s (%v)", res.IsError, text, err)
	}
	if strings.Contains(text, "org_id") {
		t.Error("list_goals exposes org_id")
	}
	if res, text = call(t, cs, "list_goals", map[string]any{"site_id": 2}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}
	if res, text = call(t, connect(t, srv.URL, "ingest"), "list_goals", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "stats:read") {
		t.Errorf("missing scope: isError=%v %s", res.IsError, text)
	}
}
