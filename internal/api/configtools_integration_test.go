//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/mcpserver"
	"github.com/adnek-com/adnek/internal/semantic"
)

// mcpServerAll is mcpServer with every store of the P2 config, tracking and organization-state tools.
func (h *harness) mcpServerAll() string {
	internal := http.NewServeMux()
	cat := semantic.DefaultCatalog()
	api.Register(internal, api.Options{Sites: h.db, IAM: h.svc, Audit: &audit.Writer{Store: h.db}, BaseURL: "https://adnek.test",
		Catalog: cat, Goals: h.db, Segments: h.db, SiteWriter: h.db, CustomReports: h.db, Privacy: h.db, Dashboards: h.db,
		Funnels: h.db, CalcMetrics: h.db, Tracking: h.db, SiteKeys: h.db, AuditLog: h.db})
	srv := httptest.NewServer(mcpserver.Handler(mcpserver.Options{Sites: h.db, Auth: auth.New(h.svc, nil), Catalog: cat,
		Audit: &audit.Writer{Store: h.db}, Goals: h.db, Segments: h.db, Dashboards: h.db, Funnels: h.db, CalcMetrics: h.db,
		Dimensions: h.db, Explore: h.db, State: h.db, BaseURL: "https://adnek.test", API: internal, Writes: h.db, Approvals: h.db}))
	h.t.Cleanup(srv.Close)
	return srv.URL
}

// TestConfigureFromClaudeCode: use case 2 of the MCP concept on Postgres with a real MCP client: a developer's
// personal token adds a website (one confirmation, idempotent by client_ref), then sets it up with one
// apply_config_plan (one diff, one confirmation), a plan with a deletion waits for one approval, a failing change
// stops a plan visibly, and the organization-state reads mask what they must.
func TestConfigureFromClaudeCode(t *testing.T) {
	h := newHarness(t)
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET mcp_enabled = true,
		mcp_scope_ceiling = '{stats:read,config:write,sites:create,sites:manage,members:read,audit:read}' WHERE org_id = $1`, h.org); err != nil {
		t.Fatal(err)
	}
	url := h.mcpServerAll()
	owner := h.login("owner@a.example")
	pat := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "claude code", "org_id": h.org,
		"scopes": []string{"stats:read", "config:write", "sites:create", "sites:manage", "members:read", "audit:read"}}))["token"].(string)
	cc := h.mcpClient(url, pat)
	count := func(q string, args ...any) int {
		var n int
		if err := h.db.Pool.QueryRow(h.ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// create_site: T1, confirmed once; the same client_ref never adds it twice.
	site := map[string]any{"name": "Docs", "domain": "docs.a.example", "timezone": "Europe/Berlin", "currency": "EUR", "client_ref": "docs-site"}
	ask := tool(t, cc, "create_site", site)
	if ask["status"] != "confirmation_required" {
		t.Fatalf("create_site = %v", ask)
	}
	done := tool(t, cc, "create_site", withArg(site, "confirm_token", ask["confirm_token"]))
	if done["status"] != "done" {
		t.Fatalf("confirmed create_site = %v", done)
	}
	siteID := done["result"].(map[string]any)["id"]
	if again := tool(t, cc, "create_site", site); again["replayed"] != true || count(`SELECT count(*) FROM sites WHERE domain = 'docs.a.example'`) != 1 {
		t.Errorf("repeated create_site = %v", again)
	}

	// One plan sets the site up: dry_run shows every change, one confirmation runs them all.
	step := func(tool string, args map[string]any) any { return map[string]any{"tool": tool, "arguments": args} }
	setup := map[string]any{"plan": []any{
		step("save_goal", map[string]any{"site_id": siteID, "name": "Signup", "match_type": "event_name", "match_value": "signup"}),
		step("save_goal", map[string]any{"site_id": siteID, "name": "Pricing", "match_type": "path_equals", "match_value": "/pricing"}),
		step("save_funnel", map[string]any{"site_id": siteID, "name": "Pricing to signup", "steps": []any{
			map[string]any{"type": "path_equals", "value": "/pricing"}, map[string]any{"type": "event_name", "value": "signup"}}}),
		step("save_custom_dimension", map[string]any{"site_id": siteID, "name": "Plan", "key": "plan", "scope": "visit"}),
		step("set_site_search", map[string]any{"site_id": siteID, "params": []string{"q"}}),
		step("update_site", map[string]any{"site_id": siteID, "excluded_query_params": []string{"invite"}}),
		step("create_publishable_key", map[string]any{"site_id": siteID, "name": "Docs snippet"}),
		step("save_dashboard", map[string]any{"site_id": siteID, "name": "Launch", "visibility": "org"}),
	}}
	dry := tool(t, cc, "apply_config_plan", withArg(setup, "dry_run", true))
	if dry["status"] != "dry_run" || dry["tier"] != "T1" || len(dry["changes"].([]any)) != 8 {
		t.Fatalf("dry_run = %v", dry)
	}
	if count(`SELECT count(*) FROM goals WHERE site_id = $1`, siteID) != 0 {
		t.Fatal("dry_run wrote")
	}
	ask = tool(t, cc, "apply_config_plan", setup)
	if ask["status"] != "confirmation_required" {
		t.Fatalf("plan = %v", ask)
	}
	done = tool(t, cc, "apply_config_plan", withArg(setup, "confirm_token", ask["confirm_token"]))
	items, _ := done["items"].([]any)
	if done["status"] != "done" || len(items) != 8 {
		t.Fatalf("confirmed plan = %v", done)
	}
	key := items[6].(map[string]any)["result"].(map[string]any)["key"].(string)
	if !strings.HasPrefix(key, "adkw_") {
		t.Errorf("publishable key = %q", key)
	}
	for q, want := range map[string]int{
		`SELECT count(*) FROM goals WHERE site_id = $1`:                             2,
		`SELECT count(*) FROM funnels WHERE site_id = $1`:                           1,
		`SELECT count(*) FROM custom_dimensions WHERE site_id = $1`:                 1,
		`SELECT count(*) FROM site_keys WHERE site_id = $1 AND revoked_at IS NULL`:  1,
		`SELECT count(*) FROM dashboards WHERE site_id = $1 AND visibility = 'org'`: 1,
	} {
		if n := count(q, siteID); n != want {
			t.Errorf("%s = %d, want %d", q, n, want)
		}
	}
	// Each change was written and audited by its REST handler, marked as coming over MCP.
	if n := count(`SELECT count(*) FROM audit_events WHERE site_id = $1 AND details->>'via' = 'mcp' AND action <> 'mcp.tool_called'`, siteID); n < 7 {
		t.Errorf("REST audit entries via mcp = %d", n)
	}
	search := h.expect(http.StatusOK, h.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/sites/%v/site-search", siteID), nil))
	privacy := h.expect(http.StatusOK, h.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/sites/%v/privacy", siteID), nil))
	if fmt.Sprint(search["params"]) != "[q]" || fmt.Sprint(privacy["excluded_query_params"]) != "[invite]" {
		t.Errorf("site search %v, privacy %v", search["params"], privacy["excluded_query_params"])
	}

	// A plan with a deletion (T2) waits for one approval of all its changes; the person approves it in adnek.
	var funnelID, keyID int64
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT id FROM funnels WHERE site_id = $1`, siteID).Scan(&funnelID); err != nil {
		t.Fatal(err)
	}
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT id FROM site_keys WHERE site_id = $1`, siteID).Scan(&keyID); err != nil {
		t.Fatal(err)
	}
	cleanup := map[string]any{"plan": []any{
		step("save_goal", map[string]any{"site_id": siteID, "name": "Docs search", "match_type": "event_name", "match_value": "search"}),
		step("delete_funnel", map[string]any{"site_id": siteID, "id": funnelID}),
		step("revoke_publishable_key", map[string]any{"site_id": siteID, "id": keyID}),
	}}
	pending := tool(t, cc, "apply_config_plan", cleanup)
	id, _ := pending["approval_id"].(string)
	if pending["status"] != "approval_pending" || pending["tier"] != "T2" || id == "" {
		t.Fatalf("plan with deletions = %v", pending)
	}
	a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+id, nil))
	if len(a["changes"].([]any)) != 3 || a["destructive"] != true || a["can_decide"] != true {
		t.Fatalf("approval = %v", a)
	}
	if a := h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); a["status"] != "approved" {
		t.Fatalf("approved = %v", a)
	}
	if count(`SELECT count(*) FROM funnels WHERE site_id = $1`, siteID) != 0 || count(`SELECT count(*) FROM goals WHERE site_id = $1`, siteID) != 3 ||
		count(`SELECT count(*) FROM site_keys WHERE site_id = $1 AND revoked_at IS NULL`, siteID) != 0 {
		t.Error("the approved plan did not run completely")
	}
	if got := tool(t, cc, "get_approval", map[string]any{"id": id}); got["status"] != "approved" || len(got["results"].([]any)) != 3 {
		t.Errorf("get_approval = %v", got)
	}

	// A change the REST API rejects (a goal name exists) stops the plan: what ran stays and is reported.
	failing := map[string]any{"client_ref": "failing-plan", "plan": []any{
		step("set_site_search", map[string]any{"site_id": siteID, "params": []string{"q", "s"}}),
		step("save_goal", map[string]any{"site_id": siteID, "name": "Signup", "match_type": "event_name", "match_value": "signup"}),
		step("save_custom_dimension", map[string]any{"site_id": siteID, "name": "Never", "key": "never", "scope": "action"}),
	}}
	ask = tool(t, cc, "apply_config_plan", failing)
	res := tool(t, cc, "apply_config_plan", withArg(failing, "confirm_token", ask["confirm_token"]))
	items, _ = res["items"].([]any)
	if res["status"] != "failed" || len(items) != 3 || items[0].(map[string]any)["status"] != "done" ||
		items[1].(map[string]any)["status"] != "failed" || items[2].(map[string]any)["status"] != "not_run" {
		t.Errorf("failing plan = %v", res)
	}
	if count(`SELECT count(*) FROM custom_dimensions WHERE key = 'never'`) != 0 {
		t.Error("a change after the failure ran")
	}
	if again := tool(t, cc, "apply_config_plan", failing); again["replayed"] != true || again["status"] != "failed" {
		t.Errorf("repeating the failed plan = %v", again) // the client_ref keeps it from running twice
	}

	// Organization state: masked email addresses, no client addresses.
	members := tool(t, cc, "list_members", map[string]any{})
	if s := fmt.Sprint(members); !strings.Contains(s, "o***@a.example") || strings.Contains(s, "owner@") {
		t.Errorf("list_members = %v", members)
	}
	events := tool(t, cc, "list_audit_events", map[string]any{"action": "goal.", "limit": 2})
	evs, _ := events["events"].([]any)
	if s := fmt.Sprint(events); len(evs) != 2 || events["next_cursor"] == nil || strings.Contains(s, "owner@a.example") || strings.Contains(s, `"ip"`) {
		t.Errorf("list_audit_events = %v", events)
	}
	more := tool(t, cc, "list_audit_events", map[string]any{"action": "goal.", "limit": 2, "cursor": events["next_cursor"]})
	if l, _ := more["events"].([]any); len(l) == 0 || fmt.Sprint(l[0]) == fmt.Sprint(evs[0]) {
		t.Errorf("next page = %v", more)
	}
}

// withArg returns a copy of m with k set to v.
func withArg(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{k: v}
	for mk, mv := range m {
		if mk != k {
			out[mk] = mv
		}
	}
	return out
}
