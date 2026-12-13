//go:build integration

package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// isolationFixture is org A's data and org B's credentials from TestIAMEndToEnd.
type isolationFixture struct {
	orgA, orgB, siteA, siteB uint32
	adminA, channelA         int64
	segmentA                 int64
	intact                   map[string]int64 // org A rows the walk and these calls must leave as they were: table -> id
	today                    string
	b, bPAT                  cred
	kpiWidget                map[string]any
	alertBody, reportBody    map[string]any
}

// bearer adds a bearer token to every request of the MCP client.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// isolationExtra extends the OpenAPI walk of TestIAMEndToEnd (SEC-05) to the surfaces it cannot see:
// org B's own routes carrying org A's ids in the body or query, /live, {token} routes and every MCP tool. None may
// answer with org A's data or act on it.
func isolationExtra(t *testing.T, s *stack, f isolationFixture) {
	t.Helper()
	with := func(base map[string]any, kv ...any) map[string]any {
		out := map[string]any{}
		for k, v := range base {
			out[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	query := map[string]any{"from": f.today, "to": f.today, "metrics": []string{"visitors"}}
	sharing := map[string]any{"cookieless": true, "consented": false, "user_ids": false}
	for _, c := range []struct {
		name, method, path string
		body               any
	}{
		{"export org A's site", http.MethodPost, "/api/v1/query/export", with(query, "site_ids", []uint32{f.siteA})},
		{"export mixed sites", http.MethodPost, "/api/v1/query/export", with(query, "site_ids", []uint32{f.siteB, f.siteA})},
		{"query compare on org A's site", http.MethodPost, "/api/v1/query", with(query, "site_ids", []uint32{f.siteA}, "compare_from", f.today, "compare_to", f.today)},
		{"site in org A", http.MethodPost, "/api/v1/sites", map[string]any{"org_id": f.orgA, "name": "x", "domain": "x2.a.example", "timezone": "UTC", "currency": "EUR"}},
		{"dashboard on org A's site", http.MethodPost, "/api/v1/dashboards", map[string]any{"site_id": f.siteA, "name": "x", "visibility": "org", "widgets": []any{f.kpiWidget}}},
		{"site group with org A's site", http.MethodPost, "/api/v1/site-groups", map[string]any{"name": "x", "site_ids": []uint32{f.siteB, f.siteA}, "sharing": sharing, "controller_confirmed": true}},
		{"org B report on org A's site", http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/reports", f.orgB), with(f.reportBody, "site_ids", []uint32{f.siteA})},
		{"org B report to org A's member", http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/reports", f.orgB), with(f.reportBody, "site_ids", []uint32{f.siteB}, "member_ids", []int64{f.adminA})},
		{"org B alert to org A's channel", http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/alerts", f.siteB), with(f.alertBody, "channels", map[string]any{"member_ids": []int64{}, "channel_ids": []int64{f.channelA}})},
		{"org B webhook to org A's channel", http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/webhooks", f.siteB), map[string]any{"channel_id": f.channelA, "events": []string{"goal"}}},
		{"org A's segment by id on org B's site", http.MethodGet, fmt.Sprintf("/api/v1/segments/%d?site_id=%d", f.segmentA, f.siteB), nil},
		{"live of org A's site", http.MethodGet, fmt.Sprintf("/api/v1/sites/%d/live", f.siteA), nil},
		{"invitation garbage token", http.MethodGet, "/api/v1/invitations/not-a-token", nil},
		{"accept garbage token", http.MethodPost, "/api/v1/invitations/not-a-token/accept", map[string]any{}},
		{"public dashboard garbage token", http.MethodGet, "/api/v1/public/dashboards/not-a-token", nil},
	} {
		for name, cr := range map[string]cred{"session": f.b, "pat": f.bPAT} {
			r := s.do(cr, c.method, c.path, c.body)
			if r.code < 400 || r.code >= 500 || strings.Contains(r.raw, "a.example") {
				t.Errorf("isolation (%s as org B %s): %s %s = %d %.300s, want 4xx without org A's data", c.name, name, c.method, c.path, r.code, r.raw)
			}
		}
	}

	// MCP: every tool, called with org B's token on org A's ids, fails or returns nothing of org A.
	c := mcp.NewClient(&mcp.Implementation{Name: "isolation", Version: "1"}, nil)
	cs, err := c.Connect(s.ctx, &mcp.StreamableClientTransport{Endpoint: s.base + "/mcp", HTTPClient: &http.Client{Transport: bearer{f.bPAT.bearer}},
		DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatalf("mcp connect as org B: %v", err)
	}
	defer func() { _ = cs.Close() }()
	tools, err := cs.ListTools(s.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, tool := range tools.Tools {
		var schema struct {
			Properties map[string]struct {
				Type any `json:"type"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		raw, _ := json.Marshal(tool.InputSchema)
		_ = json.Unmarshal(raw, &schema)
		args := map[string]any{}
		scoped := false
		for name, p := range schema.Properties {
			switch {
			case name == "site_id":
				args[name], scoped = f.siteA, true
			case name == "site_ids":
				args[name], scoped = []uint32{f.siteA}, true
			case name == "org_id":
				args[name], scoped = f.orgA, true
			case name == "from" || name == "to" || name == "date":
				args[name] = f.today
			case name == "metrics":
				args[name] = []string{"visitors"}
			case slices.Contains(schema.Required, name):
				switch fmt.Sprint(p.Type) {
				case "array":
					args[name] = []string{"x"}
				case "integer", "number":
					args[name] = 1
				default:
					args[name] = "x"
				}
			}
		}
		if !scoped {
			continue // list_sites and the like: scoped to the token's org by construction
		}
		checked++
		res, err := cs.CallTool(s.ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: args})
		if err != nil {
			continue // a protocol error is a refusal too
		}
		text := ""
		for _, ct := range res.Content {
			if tc, ok := ct.(*mcp.TextContent); ok {
				text += tc.Text
			}
		}
		if !res.IsError || strings.Contains(text, "a.example") || strings.Contains(text, "Site A") {
			t.Errorf("isolation: MCP %s on org A's ids as org B = isError %v: %.300s", tool.Name, res.IsError, text)
		}
	}
	if checked < 5 {
		t.Errorf("MCP isolation checked only %d tools", checked)
	}

	// Nothing of org A changed: every org A object org B addressed by id above and in the OpenAPI walk is still there
	// (read in system scope, past row-level security).
	for table, id := range f.intact {
		var n int
		if err := s.db.Pool.QueryRow(s.ctx, "SELECT count(*) FROM "+table+" WHERE id = $1 AND org_id = $2", id, int32(f.orgA)).Scan(&n); err != nil || n != 1 {
			t.Errorf("org A %s %d after org B's calls: %d rows, %v", table, id, n, err)
		}
	}
	if len(f.intact) < 8 {
		t.Errorf("intact check covers only %v", f.intact)
	}
}
