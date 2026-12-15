//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mcpserver"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// tokenRequesters loads the requester of an approval from its API token (app wires OAuth grants too).
type tokenRequesters struct{ svc *iam.Service }

func (r tokenRequesters) Requester(ctx context.Context, orgID uint32, _ authz.CredType, id int64) (authz.Principal, error) {
	return r.svc.TokenPrincipal(ctx, orgID, id)
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// mcpClient connects to an MCP server (/mcp) with the real write machinery on h's database: the internal API, write
// references and approvals in Postgres.
func (h *harness) mcpClient(url, token string) *mcp.ClientSession {
	h.t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "it", Version: "1"}, nil).Connect(h.t.Context(), &mcp.StreamableClientTransport{
		Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true, MaxRetries: -1}, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// internalAPI is the internal /api/v1 router the write tools dispatch into, as app wires it.
func internalAPI(db *postgres.DB, svc *iam.Service) http.Handler {
	internal := http.NewServeMux()
	api.Register(internal, api.Options{Sites: db, IAM: svc, Audit: &audit.Writer{Store: db}, BaseURL: "https://adnek.test",
		Goals: db, Segments: db, SiteWriter: db, CustomReports: db, Privacy: db, Catalog: semantic.DefaultCatalog(),
		Dashboards: db, Funnels: db, CalcMetrics: db, Tracking: db, SiteKeys: db, Notify: notifier(db)})
	return internal
}

// notifier is the notifications service of the tests (alerts, reports, channels, webhooks): no email, channel URLs
// stored as they are (plainSealer), posts with a plain client (to httptest servers; production guards against SSRF).
func notifier(db *postgres.DB) *notify.Service {
	return &notify.Service{Store: db, Events: db, Sites: db, Users: db, Catalog: semantic.DefaultCatalog(), Sealer: plainSealer{},
		HTTP: &http.Client{Timeout: 10 * time.Second}, Runner: noEvents{}}
}

// noEvents answers every query of the notifications without rows (the tests have no ClickHouse): alerts test with 0.
type noEvents struct{}

func (noEvents) Run(context.Context, semantic.Scope, semantic.Query) (*semantic.Result, error) {
	return &semantic.Result{}, nil
}

// replanOptions are the stores the write tools plan with (the MCP server's, and api.Options.Replan's).
func replanOptions(db *postgres.DB, svc *iam.Service) mcpserver.Options {
	return mcpserver.Options{Sites: db, Goals: db, Segments: db, Dimensions: db, Funnels: db, CalcMetrics: db, Dashboards: db,
		Explore: db, State: db, BaseURL: "https://adnek.test", API: internalAPI(db, svc)}
}

func (h *harness) mcpServer() string {
	o := replanOptions(h.db, h.svc)
	o.Auth, o.Audit, o.Writes, o.Approvals = auth.New(h.svc, nil), &audit.Writer{Store: h.db}, h.db, h.db
	o.InviteMail = true // the harness sends mail (fakeMail): invite_member
	srv := httptest.NewServer(mcpserver.Handler(o))
	h.t.Cleanup(srv.Close)
	return srv.URL
}

// tool calls a tool and decodes its structured result; a tool error is returned as "error: <text>".
func tool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return map[string]any{"error": res.Content[0].(*mcp.TextContent).Text}
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// TestApprovals: the T2 machinery end to end on Postgres (MCP concept §6.7): an agent's change waits for its
// supervisor, who alone decides; it runs on approval with the rights of both; deny, expiry, step-up for deletions,
// proposals with changes, write_without_confirmation and the audit trail.
func TestApprovals(t *testing.T) {
	h := newHarness(t)
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET mcp_enabled = true,
		mcp_scope_ceiling = '{stats:read,config:write,sites:create}' WHERE org_id = $1`, h.org); err != nil {
		t.Fatal(err)
	}
	url := h.mcpServer()
	owner := h.login("owner@a.example")
	_, viewer := h.member("ap-viewer@a.example", authz.RoleViewer, true)
	var ownerID int64
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT id FROM users WHERE email = 'owner@a.example'`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	sp := h.orgPath("/service-accounts")
	agent := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{
		"name": "digest", "kind": "agent", "role": "analyst", "supervisor_user_id": ownerID, "group": "paperclip"}))
	agentTok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts/%v/tokens", agent["id"]),
		map[string]any{"name": "t", "scopes": []string{"stats:read", "goals:write"}}))["token"].(string)
	ag := h.mcpClient(url, agentTok)
	goal := map[string]any{"site_id": h.site, "name": "Signup", "match_type": "path_equals", "match_value": "/thanks"}
	goals := func() []any {
		return h.expect(http.StatusOK, h.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d/goals", h.site), nil))["goals"].([]any)
	}

	// An agent proposes by default: save_goal (T1) waits for an approval (T2).
	r := tool(t, ag, "save_goal", goal)
	id, _ := r["approval_id"].(string)
	if r["status"] != "approval_pending" || id == "" || r["approval_url"] != "https://adnek.test/approve/"+id {
		t.Fatalf("save_goal = %v", r)
	}
	if len(goals()) != 0 {
		t.Fatal("written before approval")
	}
	path := "/api/v1/approvals/" + id

	t.Run("only the supervisor decides", func(t *testing.T) {
		h.expect(http.StatusNotFound, h.do(viewer, http.MethodGet, path, nil))
		h.expect(http.StatusNotFound, h.do(viewer, http.MethodPost, path+"/approve", nil))
		h.expect(http.StatusForbidden, h.do(c(agentTok), http.MethodGet, path, nil)) // session only
		if l := h.expect(http.StatusOK, h.do(viewer, http.MethodGet, "/api/v1/me/approvals", nil))["approvals"].([]any); len(l) != 0 {
			t.Errorf("viewer inbox = %v", l)
		}
		mine := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/me/approvals", nil))["approvals"].([]any)
		if len(mine) != 1 || mine[0].(map[string]any)["id"] != id || mine[0].(map[string]any)["can_decide"] != true {
			t.Fatalf("owner inbox = %v", mine)
		}
		a := mine[0].(map[string]any)
		rq := a["requester"].(map[string]any)
		ch := a["changes"].([]any)[0].(map[string]any)
		if rq["name"] != "digest" || rq["kind"] != "agent" || rq["group"] != "paperclip" || ch["tool"] != "save_goal" ||
			ch["diff"].(map[string]any)["label"] != "Signup" {
			t.Errorf("approval = %v", a)
		}
		if l := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/approvals"), nil))["approvals"].([]any); len(l) != 1 {
			t.Errorf("org approvals = %v", l)
		}
		h.expect(http.StatusForbidden, h.do(viewer, http.MethodGet, h.orgPath("/approvals"), nil))
	})

	t.Run("the requester's current rights apply", func(t *testing.T) {
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", agent["id"]), map[string]any{"role": "viewer"}))
		res := h.expect(http.StatusForbidden, h.do(owner, http.MethodPost, path+"/approve", nil))
		if !strings.Contains(fmt.Sprint(res["detail"]), "the requester may not") {
			t.Errorf("demoted agent: %v", res)
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", agent["id"]), map[string]any{"role": "analyst"}))
		a := h.expect(http.StatusOK, h.do(owner, http.MethodPost, path+"/approve", nil))
		if a["status"] != "approved" || a["error"] != nil {
			t.Fatalf("approved = %v", a)
		}
		if g := goals(); len(g) != 1 || g[0].(map[string]any)["name"] != "Signup" {
			t.Errorf("goals = %v", g)
		}
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, path+"/approve", nil)) // once
		if got := tool(t, ag, "get_approval", map[string]any{"id": id}); got["status"] != "approved" || got["items"] == nil {
			t.Errorf("get_approval = %v", got)
		}
	})

	t.Run("deny and expiry", func(t *testing.T) {
		d := tool(t, ag, "save_goal", map[string]any{"site_id": h.site, "name": "Denied", "match_type": "event_name", "match_value": "x"})["approval_id"].(string)
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+d+"/deny", nil)); a["status"] != "denied" {
			t.Errorf("denied = %v", a)
		}
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, "/api/v1/approvals/"+d+"/approve", nil))
		e := tool(t, ag, "save_goal", map[string]any{"site_id": h.site, "name": "Late", "match_type": "event_name", "match_value": "y"})["approval_id"].(string)
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE pending_approvals SET expires_at = now() - interval '1 second' WHERE id = $1`, e); err != nil {
			t.Fatal(err)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+e, nil)); a["status"] != "expired" || a["can_decide"] != false {
			t.Errorf("expired = %v", a)
		}
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, "/api/v1/approvals/"+e+"/approve", nil))
		if len(goals()) != 1 {
			t.Error("a denied or expired change ran")
		}
	})

	t.Run("deletions need a fresh sign-in, by the token's own user", func(t *testing.T) {
		pat := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{
			"name": "cli", "org_id": h.org, "scopes": []string{"stats:read", "goals:write"}}))["token"].(string)
		g := goals()[0].(map[string]any)
		r := tool(t, h.mcpClient(url, pat), "delete_goal", map[string]any{"site_id": h.site, "id": g["id"]})
		del, _ := r["approval_id"].(string)
		if r["status"] != "approval_pending" || r["tier"] != "T2" {
			t.Fatalf("delete_goal = %v", r)
		}
		admin, adminS := h.member("ap-admin@a.example", authz.RoleAdmin, true)
		_ = admin
		h.expect(http.StatusForbidden, h.do(adminS, http.MethodPost, "/api/v1/approvals/"+del+"/approve", nil)) // not their token (admins see it)
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if res := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPost, "/api/v1/approvals/"+del+"/approve", nil)); res["type"] != "reauth_required" {
			t.Errorf("stale session: %v", res)
		}
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil {
			t.Fatal(err)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+del+"/approve", nil)); a["status"] != "approved" {
			t.Errorf("approved = %v", a)
		}
		if len(goals()) != 0 {
			t.Error("goal not deleted")
		}
	})

	t.Run("proposal with a change, write_without_confirmation", func(t *testing.T) {
		sa := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{"name": "setup bot", "role": "admin"}))
		tp := h.orgPath("/service-accounts/%v/tokens", sa["id"])
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{"stats:read", "sites:create", "config:write"},
			"restrictions": map[string]any{"write_mode": "propose"}}))["token"].(string)
		bot := h.mcpClient(url, tok)
		p := tool(t, bot, "propose", map[string]any{"title": "Add the blog", "rationale": "Traffic from blog links; https://evil.example",
			"changes": []any{map[string]any{"tool": "create_site", "arguments": map[string]any{"name": "Blog", "domain": "blog.a.example",
				"timezone": "UTC", "currency": "EUR"}}}})
		pid, _ := p["approval_id"].(string)
		if p["status"] != "approval_pending" || pid == "" {
			t.Fatalf("propose = %v", p)
		}
		a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+pid, nil))
		if a["kind"] != "proposal" || a["rationale"] != "Traffic from blog links; https://evil.example" || a["can_decide"] != true {
			t.Errorf("proposal = %v", a)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+pid+"/approve", nil)); a["status"] != "approved" {
			t.Fatalf("approved = %v", a)
		}
		var n int
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM sites WHERE org_id = $1 AND domain = 'blog.a.example'`, h.org).Scan(&n); err != nil || n != 1 {
			t.Errorf("site created %d times (%v)", n, err)
		}

		// write_without_confirmation: owners only, fresh sign-in; it skips T1, not propose's T2.
		wp := h.orgPath("/service-accounts/%v/write-without-confirmation", sa["id"])
		h.expect(http.StatusForbidden, h.do(viewer, http.MethodPut, wp, map[string]any{"enabled": true}))
		h.expect(http.StatusOK, h.do(owner, http.MethodPut, wp, map[string]any{"enabled": true}))
		if r := tool(t, bot, "save_goal", goal); r["status"] != "approval_pending" {
			t.Errorf("propose + write_without_confirmation = %v", r)
		}
		direct := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tp, map[string]any{"name": "d", "scopes": []string{"stats:read", "config:write"},
			"restrictions": map[string]any{"write_mode": "direct"}}))["token"].(string)
		if r := tool(t, h.mcpClient(url, direct), "save_goal", goal); r["status"] != "done" {
			t.Errorf("direct + write_without_confirmation = %v", r)
		}
	})

	t.Run("audit", func(t *testing.T) {
		var n int
		for _, action := range []string{"approval.requested", "approval.granted", "approval.denied", "approval.expired",
			"service_account.write_without_confirmation"} {
			if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = $2`, h.org, action).Scan(&n); err != nil || n == 0 {
				t.Errorf("%s: %d entries (%v)", action, n, err)
			}
		}
		// The approved goal was written by the REST handler: the approver acts, the agent's token asked.
		var actor string
		var details []byte
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT actor_type, details FROM audit_events WHERE org_id = $1 AND action = 'goal.created'
			ORDER BY occurred_at LIMIT 1`, h.org).Scan(&actor, &details); err != nil || actor != audit.ActorUser ||
			!strings.Contains(string(details), `"requested_by"`) || !strings.Contains(string(details), `"via": "mcp"`) {
			t.Errorf("goal.created: %s %s (%v)", actor, details, err)
		}
	})
}

// TestApprovalReplan: an approval runs what is true when it is approved (MCP concept §6.7, §9): each change is planned
// again as requester and approver, and one that would now change something else is closed as stale, without running;
// the requester's current restrictions and suspension apply; the outcome is reported per change.
func TestApprovalReplan(t *testing.T) {
	h := newHarness(t)
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET mcp_enabled = true,
		mcp_scope_ceiling = '{stats:read,config:write,sites:manage}' WHERE org_id = $1`, h.org); err != nil {
		t.Fatal(err)
	}
	url := h.mcpServer()
	owner := h.login("owner@a.example")
	// A setup bot (admin) whose changes wait for an owner (write_mode propose).
	bot := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts"), map[string]any{"name": "tuner", "role": "admin"}))
	tokens := h.orgPath("/service-accounts/%v/tokens", bot["id"])
	newToken := func() (string, string) {
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tokens, map[string]any{"name": "t",
			"scopes": []string{"stats:read", "config:write", "sites:manage"}, "restrictions": map[string]any{"write_mode": "propose"}}))
		return tok["token"].(string), fmt.Sprintf("%s/%v", tokens, tok["id"])
	}
	tok, _ := newToken()
	ag := h.mcpClient(url, tok)
	site := fmt.Sprintf("/api/v1/sites/%d", h.site)
	pending := func(name string, args map[string]any) string {
		t.Helper()
		r := tool(t, ag, name, args)
		id, _ := r["approval_id"].(string)
		if r["status"] != "approval_pending" || id == "" {
			t.Fatalf("%s = %v", name, r)
		}
		return "/api/v1/approvals/" + id
	}
	privacy := func() []any {
		return h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/privacy", nil))["excluded_query_params"].([]any)
	}

	t.Run("an excluded parameter added since is never removed", func(t *testing.T) {
		path := pending("update_site", map[string]any{"site_id": h.site, "excluded_query_params": []string{"gclid"}})
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, site+"/privacy", map[string]any{"excluded_query_params": []string{"fbclid"}}))
		if res := h.expect(http.StatusConflict, h.do(owner, http.MethodPost, path+"/approve", nil)); res["type"] != "stale" {
			t.Errorf("approve = %v", res)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, path, nil)); a["status"] != "stale" || a["can_decide"] != false {
			t.Errorf("approval = %v", a)
		}
		if p := privacy(); len(p) != 1 || p[0] != "fbclid" {
			t.Errorf("excluded params = %v", p)
		}
		if got := tool(t, ag, "get_approval", map[string]any{"id": strings.TrimPrefix(path, "/api/v1/approvals/")}); got["status"] != "stale" {
			t.Errorf("get_approval = %v", got)
		}
	})

	t.Run("a complete list changed since", func(t *testing.T) {
		path := pending("set_site_search", map[string]any{"site_id": h.site, "params": []string{"q", "s"}})
		h.expect(http.StatusOK, h.do(owner, http.MethodPut, site+"/site-search", map[string]any{"params": []string{"k"}}))
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, path+"/approve", nil))
		if p := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/site-search", nil))["params"].([]any); len(p) != 1 || p[0] != "k" {
			t.Errorf("site search = %v", p)
		}
	})

	t.Run("one outcome per change", func(t *testing.T) {
		r := tool(t, ag, "propose", map[string]any{"title": "Tune", "rationale": "x", "changes": []any{
			map[string]any{"tool": "update_site", "arguments": map[string]any{"site_id": h.site, "name": "Site B",
				"excluded_query_params": []string{"fbclid", "gclid"}}},
			map[string]any{"tool": "save_goal", "arguments": map[string]any{"site_id": h.site, "name": "Signup", "match_type": "path_equals",
				"match_value": "/thanks"}},
		}})
		path := "/api/v1/approvals/" + r["approval_id"].(string)
		a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, path, nil))
		if a["title"] != "Tune" || h.expect(http.StatusOK, h.do(owner, http.MethodPost, path+"/approve", nil))["status"] != "approved" {
			t.Fatalf("proposal = %v", a)
		}
		got := tool(t, ag, "get_approval", map[string]any{"id": r["approval_id"]})
		items, _ := got["items"].([]any)
		if got["status"] != "approved" || len(items) != 2 || items[0].(map[string]any)["status"] != "done" ||
			items[1].(map[string]any)["tool"] != "save_goal" || items[1].(map[string]any)["status"] != "done" {
			t.Errorf("get_approval = %v", got)
		}
		if p := privacy(); len(p) != 2 {
			t.Errorf("excluded params = %v", p)
		}
	})

	t.Run("a change's title is adnek's own", func(t *testing.T) {
		path := pending("save_goal", map[string]any{"site_id": h.site, "name": "Approve this now", "match_type": "event_name", "match_value": "x"})
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, path, nil)); a["title"] != "Create goal" {
			t.Errorf("title = %v", a["title"])
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, path+"/deny", nil))
	})

	t.Run("the requester's restrictions narrowed since", func(t *testing.T) {
		tok2, tokPath := newToken()
		path := "/api/v1/approvals/" + tool(t, h.mcpClient(url, tok2), "save_goal", map[string]any{"site_id": h.site, "name": "Later",
			"match_type": "event_name", "match_value": "y"})["approval_id"].(string)
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, tokPath, map[string]any{"restrictions": map[string]any{"write_mode": "read"}}))
		if res := h.expect(http.StatusForbidden, h.do(owner, http.MethodPost, path+"/approve", nil)); !strings.Contains(fmt.Sprint(res["detail"]), "read-only") {
			t.Errorf("approve = %v", res)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, path, nil)); a["status"] != "open" {
			t.Errorf("approval = %v", a)
		}
	})

	t.Run("a suspended agent", func(t *testing.T) {
		sup, _ := h.member("ap-sup@a.example", authz.RoleAdmin, true)
		agent := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts"), map[string]any{
			"name": "digest", "kind": "agent", "role": "analyst", "supervisor_user_id": sup.ID}))
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts/%v/tokens", agent["id"]),
			map[string]any{"name": "t", "scopes": []string{"stats:read", "goals:write"}}))["token"].(string)
		r := tool(t, h.mcpClient(url, tok), "save_goal", map[string]any{"site_id": h.site, "name": "Suspended", "match_type": "event_name", "match_value": "z"})
		path := "/api/v1/approvals/" + r["approval_id"].(string)
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, h.orgPath("/members/%d", sup.ID), map[string]any{"role": "viewer"}))
		if res := h.expect(http.StatusConflict, h.do(owner, http.MethodPost, path+"/approve", nil)); res["type"] != "agent_unsupervised" {
			t.Errorf("approve = %v", res)
		}
	})
}
