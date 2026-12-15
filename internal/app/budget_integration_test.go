//go:build integration

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestCostBudgetEndToEnd: a token's cost budget read_bytes_per_day over /mcp, with the queries reading through the read
// user's row policies (startStack). The call that uses the budget up runs to its end, get_access reports the bytes
// read, and further tool calls are refused with a message the model can act on.
func TestCostBudgetEndToEnd(t *testing.T) {
	s := startStack(t)
	org, err := s.db.CreateOrg(s.ctx, "Budget")
	if err != nil {
		t.Fatal(err)
	}
	site, err := s.db.AddSite(s.ctx, org.ID, sites.Site{Name: "Web", Domain: "www.budget.test"})
	if err != nil {
		t.Fatal(err)
	}
	s.member("owner@budget.test", org.ID, authz.RoleOwner)
	c := cred{cookie: s.login("owner@budget.test")}
	pageview := map[string]any{"site": site.ID, "type": "pageview", "url": "https://www.budget.test/"}
	eventually(t, 10*time.Second, func() error { // the collector's registry loads the new site on a miss
		if r := s.do(cred{}, http.MethodPost, "/api/event", pageview, "User-Agent: "+groupUA); r.code != http.StatusAccepted {
			return fmt.Errorf("event: %d %s", r.code, r.raw)
		}
		return nil
	})
	today := time.Now().UTC().Format(time.DateOnly)
	query := map[string]any{"site_ids": []uint32{site.ID}, "from": today, "to": today, "metrics": []string{"pageviews"}}
	eventually(t, 30*time.Second, func() error {
		if r := s.do(c, http.MethodPost, "/api/v1/query", query); !strings.Contains(r.raw, `"rows":[[1]]`) {
			return fmt.Errorf("pageviews: %s", r.raw)
		}
		return nil
	})

	tok := s.must(http.StatusCreated, s.do(c, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": org.ID, "name": "budget",
		"scopes": []string{"stats:read"}, "restrictions": map[string]any{"limits": map[string]any{"read_bytes_per_day": 1}}})).str("token")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "budget", Version: "1"}, nil).Connect(s.ctx, &mcp.StreamableClientTransport{
		Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{tok}}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	call := func(tool string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if res.IsError {
			text := ""
			for _, ct := range res.Content {
				if tc, ok := ct.(*mcp.TextContent); ok {
					text += tc.Text
				}
			}
			return text, false
		}
		b, _ := json.Marshal(res.StructuredContent)
		return string(b), true
	}
	if out, ok := call("query", query); !ok || !strings.Contains(out, `"rows":[[1]]`) {
		t.Fatalf("query within the budget: %s", out)
	}
	out, ok := call("get_access", map[string]any{})
	var access struct {
		Limits struct {
			Calls []struct {
				Limit     string `json:"limit"`
				Max, Used int64
			} `json:"calls"`
		} `json:"limits"`
	}
	if err := json.Unmarshal([]byte(out), &access); !ok || err != nil || len(access.Limits.Calls) != 1 ||
		access.Limits.Calls[0].Limit != "read_bytes_per_day" || access.Limits.Calls[0].Max != 1 || access.Limits.Calls[0].Used < 1 {
		t.Errorf("get_access after the budget is used up: %s", out)
	}
	if out, ok := call("query", query); ok || !strings.Contains(out, "read per day is used up") {
		t.Errorf("query over the budget: %v %s", ok, out)
	}
}
