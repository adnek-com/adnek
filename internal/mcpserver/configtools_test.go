package mcpserver

import (
	"context"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// seeded are the ids of the objects seedConfig adds to site 1 of org 1: shared ones, so every admin may change them.
type seeded struct{ segment, dashboard, report, funnel, calc, dimension, key int64 }

func seedConfig(t *testing.T, d *writeDeps) seeded {
	t.Helper()
	ctx, one := t.Context(), uint32(1)
	var s seeded
	seg, _ := d.segments.CreateSegment(ctx, sites.Segment{OrgID: 1, SiteID: &one, Name: "Germany", Filter: "country==DE", Visibility: sites.SegmentOrg})
	db, _ := d.cfg.CreateDashboard(ctx, sites.Dashboard{OrgID: 1, SiteID: &one, Name: "Board", Visibility: sites.SegmentOrg})
	r, _ := d.cfg.CreateCustomReport(ctx, sites.CustomReport{OrgID: 1, SiteID: 1, Name: "Top pages", Visibility: sites.SegmentOrg,
		Definition: sites.ReportDefinition{Metrics: []string{"visitors"}, Dimensions: []string{"page"}}})
	f, _ := d.cfg.CreateFunnel(ctx, sites.Funnel{OrgID: 1, SiteID: 1, Name: "Signup", FunnelDefinition: steps})
	c, _ := d.cfg.CreateCalculatedMetric(ctx, sites.CalculatedMetric{OrgID: 1, Name: "Pages per visitor", Op: "ratio",
		MetricA: "pageviews", MetricB: "visitors", Format: "number"})
	dim, _ := d.cfg.CreateCustomDimension(ctx, 1, sites.CustomDimension{SiteID: 1, Name: "Plan", Key: "plan", Scope: "visit", Active: true})
	k, _ := d.cfg.CreateSiteKey(ctx, sites.Key{OrgID: 1, SiteID: 1, Name: "Website", Last4: "abcd"})
	s.segment, s.dashboard, s.report, s.funnel, s.calc, s.dimension, s.key = seg.ID, db.ID, r.ID, f.ID, c.ID, dim.ID, k.ID
	return s
}

var steps = sites.FunnelDefinition{Steps: []sites.FunnelStep{{Type: "path_equals", Value: "/pricing"}, {Type: "path_equals", Value: "/signup"}}}

// configCases are a call of every P2 config and tracking tool with its base tier.
func configCases(s seeded) []struct {
	tool string
	args map[string]any
	tier string
} {
	stepArgs := []any{map[string]any{"type": "path_equals", "value": "/a"}, map[string]any{"type": "event_name", "value": "paid"}}
	def := map[string]any{"metrics": []string{"visitors"}}
	return []struct {
		tool string
		args map[string]any
		tier string
	}{
		{"delete_segment", map[string]any{"id": s.segment}, "T1"},
		{"save_dashboard", map[string]any{"site_id": 1, "name": "Mine"}, "T0"},
		{"save_dashboard", map[string]any{"site_id": 1, "name": "Team", "visibility": "org"}, "T1"},
		{"save_dashboard", map[string]any{"site_id": 1, "id": s.dashboard, "name": "Board 2"}, "T1"},
		{"delete_dashboard", map[string]any{"site_id": 1, "id": s.dashboard}, "T1"},
		{"save_report", map[string]any{"site_id": 1, "name": "Visitors", "definition": def}, "T0"},
		{"save_report", map[string]any{"site_id": 1, "id": s.report, "name": "Top", "definition": def}, "T1"},
		{"delete_report", map[string]any{"site_id": 1, "id": s.report}, "T1"},
		{"save_funnel", map[string]any{"site_id": 1, "name": "Checkout", "steps": stepArgs}, "T1"},
		{"save_funnel", map[string]any{"site_id": 1, "id": s.funnel, "name": "Signup 2", "steps": stepArgs, "archived": true}, "T1"},
		{"delete_funnel", map[string]any{"site_id": 1, "id": s.funnel}, "T2"},
		{"save_calculated_metric", map[string]any{"name": "Views per visit", "op": "ratio", "metric_a": "pageviews", "metric_b": "visits", "format": "number"}, "T1"},
		{"save_calculated_metric", map[string]any{"id": s.calc, "name": "PPV", "op": "ratio", "metric_a": "pageviews", "metric_b": "visitors", "format": "number"}, "T1"},
		{"delete_calculated_metric", map[string]any{"id": s.calc}, "T2"},
		{"save_custom_dimension", map[string]any{"site_id": 1, "name": "Tier", "key": "tier", "scope": "action"}, "T1"},
		{"save_custom_dimension", map[string]any{"site_id": 1, "id": s.dimension, "name": "Plan", "key": "plan", "scope": "visit", "active": false}, "T1"},
		{"set_site_search", map[string]any{"site_id": 1, "params": []string{"q", "query"}}, "T1"},
		{"update_site", map[string]any{"site_id": 1, "name": "Shop 2", "timezone": "Europe/Berlin", "excluded_query_params": []string{"ref"}}, "T1"},
		{"create_publishable_key", map[string]any{"site_id": 1, "name": "iOS app"}, "T1"},
		{"revoke_publishable_key", map[string]any{"site_id": 1, "id": s.key}, "T2"},
	}
}

// snapshot is the state a call may change: configuration, sites, approvals and write references.
func snapshot(d *writeDeps) string {
	c := d.cfg
	b, _ := json.Marshal([]any{c.dashboards, c.reports, c.funnels, c.calcs, c.dims, c.search, c.keys, c.privacy, d.segments.list,
		d.siteW.sites, len(d.approvals.list), len(d.writes.m)})
	return string(b)
}

// TestConfigToolTiers: every config and tracking tool plans adnek's diff without side effects (dry_run), and is
// released by its tier for each write mode: T0 runs, T1 asks for a confirmation (an approval under propose; runs for
// write_without_confirmation), T2 always asks for an approval.
func TestConfigToolTiers(t *testing.T) {
	want := map[string][3]string{ // pat (direct), agent (propose), skip (write_without_confirmation)
		"T0": {"done", "done", "done"},
		"T1": {"confirmation_required", "approval_pending", "done"},
		"T2": {"approval_pending", "approval_pending", "approval_pending"},
	}
	for i := range configCases(seeded{}) {
		url, d, sink := writeServer(t)
		c := configCases(seedConfig(t, d))[i]
		args := c.args
		before := snapshot(d)
		dry := writeCall(t, connect(t, url, "pat"), c.tool, with(args, "dry_run", true))
		if dry.Status != "dry_run" || dry.Tier != c.tier || dry.Diff == nil || dry.Diff.Object == "" || len(dry.Diff.Fields) == 0 {
			t.Errorf("%s %v dry_run = %+v", c.tool, args, dry)
		}
		if after := snapshot(d); after != before {
			t.Errorf("%s dry_run changed state:\n%s\n%s", c.tool, before, after)
		}
		for i, tok := range []string{"pat", "agent", "skip"} {
			got := writeCall(t, connect(t, url, tok), c.tool, args)
			if got.Status != want[c.tier][i] {
				t.Errorf("%s %s %v: status %q, want %q (%s)", tok, c.tool, args, got.Status, want[c.tier][i], got.Summary)
			}
		}
		// What ran went through the REST handler and its audit, marked as coming over MCP.
		var restAudit bool
		for _, e := range sink.take() {
			restAudit = restAudit || e.Details["via"] == "mcp" && e.Action != "mcp.tool_called" && !strings.HasPrefix(e.Action, "approval.")
		}
		if c.tier != "T2" && !restAudit {
			t.Errorf("%s: no REST audit entry via mcp", c.tool)
		}
	}
}

// TestConfigToolEffects: the changes reach the stores as planned, with field allowlists and privacy kept.
func TestConfigToolEffects(t *testing.T) {
	url, d, _ := writeServer(t)
	s := seedConfig(t, d)
	skip := connect(t, url, "skip")

	// update_site: only its fields; adding an excluded parameter is fine, removing one stays in the UI.
	for _, extra := range []map[string]any{{"tracking_host": "evil.example"}, {"custom_js": "alert(1)"}, {"visitor_log_enabled": true},
		{"features": []string{"recordings"}}} {
		args := map[string]any{"site_id": 1, "name": "x"}
		maps.Copy(args, extra)
		if res, _ := skip.CallTool(t.Context(), &mcp.CallToolParams{Name: "update_site", Arguments: args}); res != nil && !res.IsError {
			t.Errorf("update_site %v accepted", extra)
		}
	}
	if got := writeCall(t, skip, "update_site", map[string]any{"site_id": 1, "excluded_query_params": []string{"ref", "gclid"}}); got.Status != "done" {
		t.Fatalf("add excluded params = %+v", got)
	}
	if p := d.cfg.privacy[1].ExcludedQueryParams; !slices.Equal(p, []string{"ref", "gclid"}) {
		t.Errorf("excluded params = %v", p)
	}
	if res, text := call(t, skip, "update_site", map[string]any{"site_id": 1, "excluded_query_params": []string{"ref"}}); !res.IsError ||
		!strings.Contains(text, "loosens privacy") {
		t.Errorf("remove an excluded param: %v %s", res.IsError, text)
	}
	if res, text := call(t, skip, "update_site", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "nothing to change") {
		t.Errorf("empty update_site: %v %s", res.IsError, text)
	}

	// create_publishable_key returns the key once, as the UI shows it; get_site_state never does.
	k := writeCall(t, skip, "create_publishable_key", map[string]any{"site_id": 1, "name": "iOS app", "allowed_origins": []string{"https://shop.example"}})
	res, _ := k.Result.(map[string]any)
	if key, _ := res["key"].(string); !strings.HasPrefix(key, iam.PrefixPublishable) || res["last4"] != key[len(key)-4:] {
		t.Errorf("created key = %+v", k.Result)
	}

	// save_funnel archives, save_custom_dimension deactivates, set_site_search replaces.
	writeCall(t, skip, "save_funnel", map[string]any{"site_id": 1, "id": s.funnel, "name": "Signup", "steps": steps.Steps, "archived": true})
	writeCall(t, skip, "save_custom_dimension", map[string]any{"site_id": 1, "id": s.dimension, "name": "Plan", "key": "plan", "scope": "visit", "active": false})
	writeCall(t, skip, "set_site_search", map[string]any{"site_id": 1, "params": []string{"q"}})
	if f := d.cfg.funnels[0]; !f.Archived || f.Name != "Signup" || d.cfg.dims[0].Active || !slices.Equal(d.cfg.search[1], []string{"q"}) {
		t.Errorf("funnel %+v, dimension %+v, search %v", f, d.cfg.dims[0], d.cfg.search)
	}

	// Unknown objects read like invisible ones; a private dashboard of another person is unknown.
	other, two := uint32(1), int64(8)
	priv, _ := d.cfg.CreateDashboard(t.Context(), sites.Dashboard{OrgID: 1, SiteID: &other, Name: "Theirs", Visibility: sites.SegmentPrivate,
		Owner: sites.Owner{UserID: two}})
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"delete_dashboard", map[string]any{"site_id": 1, "id": priv.ID}},
		{"delete_funnel", map[string]any{"site_id": 1, "id": 999}},
		{"delete_segment", map[string]any{"id": 999}},
		{"revoke_publishable_key", map[string]any{"site_id": 1, "id": 999}},
		{"save_funnel", map[string]any{"site_id": 2, "name": "x", "steps": steps.Steps}},
	} {
		if res, text := call(t, skip, c.tool, c.args); !res.IsError || !strings.Contains(text, "not found") {
			t.Errorf("%s %v: %v %s", c.tool, c.args, res.IsError, text)
		}
	}
}

// TestConfigClientRef: a repeated call with the same client_ref changes nothing again.
func TestConfigClientRef(t *testing.T) {
	url, d, _ := writeServer(t)
	skip := connect(t, url, "skip")
	args := map[string]any{"site_id": 1, "name": "Checkout", "steps": steps.Steps, "client_ref": "funnel-1"}
	first, again := writeCall(t, skip, "save_funnel", args), writeCall(t, skip, "save_funnel", args)
	if first.Status != "done" || !again.Replayed || len(d.cfg.funnels) != 1 {
		t.Errorf("first %+v, again %+v, funnels %d", first, again, len(d.cfg.funnels))
	}
	plan := map[string]any{"client_ref": "plan-1", "plan": []any{
		map[string]any{"tool": "save_goal", "arguments": goal},
		map[string]any{"tool": "set_site_search", "arguments": map[string]any{"site_id": 1, "params": []string{"q"}}},
	}}
	if p1, p2 := writeCall(t, skip, "apply_config_plan", plan), writeCall(t, skip, "apply_config_plan", plan); p1.Status != "done" || !p2.Replayed {
		t.Errorf("plan %+v, again %+v", p1, p2)
	}
	if g, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(g) != 1 {
		t.Errorf("goals = %d, want 1", len(g))
	}
}

// TestConfigPermissions: the org's MCP ceiling, the token's scopes and data classes gate the tools.
func TestConfigPermissions(t *testing.T) {
	exc := func(_ context.Context, _, _ uint32, fp string) (*semantic.ExceptionGroup, error) {
		return &semantic.ExceptionGroup{Fingerprint: fp, State: "open"}, nil
	}
	o, d := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil), Exception: exc, ErrorStates: &fakeStates{}})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	s := seedConfig(t, d)
	listed := func(tok string) []string {
		tl, err := connect(t, srv.URL, tok).ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range tl.Tools {
			names = append(names, tool.Name)
		}
		return names
	}
	pat, reports, noerr := listed("pat"), listed("reports"), listed("noerr")
	for _, c := range configCases(s) {
		if !slices.Contains(pat, c.tool) || slices.Contains(reports, c.tool) {
			t.Errorf("%s: listed for the configuration ceiling %v, for the reports ceiling %v", c.tool, slices.Contains(pat, c.tool),
				slices.Contains(reports, c.tool))
		}
		if res, text := call(t, connect(t, srv.URL, "reports"), c.tool, c.args); !res.IsError || !strings.Contains(text, "MCP policy") {
			t.Errorf("%s under the reports ceiling: %v %s", c.tool, res.IsError, text)
		}
	}
	// A token without the scope: a tool error the model can act on (static tokens cannot step up).
	if res, text := call(t, connect(t, srv.URL, "noscope"), "save_funnel", map[string]any{"site_id": 1, "name": "x", "steps": steps.Steps}); !res.IsError ||
		!strings.Contains(text, "lacks scope funnels:write") {
		t.Errorf("without the scope: %v %s", res.IsError, text)
	}
	// set_error_group_state reads error texts: a credential denied the class neither sees nor calls it.
	if !slices.Contains(pat, "set_error_group_state") || slices.Contains(noerr, "set_error_group_state") || !slices.Contains(noerr, "save_funnel") {
		t.Errorf("error_text class: pat %v, noerr %v", pat, noerr)
	}
	if res, _ := call(t, connect(t, srv.URL, "noerr"), "set_error_group_state", map[string]any{"site_id": 1, "fingerprint": "0123456789abcdef", "state": "resolved"}); !res.IsError {
		t.Error("set_error_group_state with error_text denied ran")
	}
	if got := writeCall(t, connect(t, srv.URL, "pat"), "set_error_group_state", map[string]any{"site_id": 1, "fingerprint": "0123456789abcdef",
		"state": "resolved", "dry_run": true}); got.Tier != "T0" || got.Diff.Fields[0].Before != "open" || got.Diff.Fields[0].After != "resolved" {
		t.Errorf("set_error_group_state dry_run = %+v", got)
	}
}

// TestApplyConfigPlan: a plan is planned as a whole (one diff), released once at its highest tier (one approval for all
// under T2) and runs in order, reporting each change; a failure stops it without hiding what ran.
func TestApplyConfigPlan(t *testing.T) {
	url, d, _ := writeServer(t)
	s := seedConfig(t, d)
	pat, skip := connect(t, url, "pat"), connect(t, url, "skip")
	step := func(tool string, args map[string]any) any { return map[string]any{"tool": tool, "arguments": args} }

	mixed := map[string]any{"plan": []any{
		step("save_goal", goal), // T1
		step("save_dashboard", map[string]any{"site_id": 1, "name": "Mine"}), // T0
		step("delete_funnel", map[string]any{"site_id": 1, "id": s.funnel}),  // T2
	}}
	dry := writeCall(t, pat, "apply_config_plan", with(mixed, "dry_run", true))
	if dry.Status != "dry_run" || dry.Tier != "T2" || len(dry.Changes) != 3 || dry.Changes[2].Action != "delete" || dry.Diff != nil {
		t.Fatalf("dry_run = %+v", dry)
	}
	got := writeCall(t, pat, "apply_config_plan", mixed)
	if got.Status != "approval_pending" || got.Tier != "T2" || len(d.approvals.list) != 1 {
		t.Fatalf("mixed plan = %+v", got)
	}
	if a := d.approvals.list[0]; len(a.Changes) != 3 || !a.Destructive || a.Changes[0].Tool != "save_goal" || a.Changes[2].Tool != "delete_funnel" ||
		!strings.Contains(string(a.Changes[1].Args), `"name":"Mine"`) {
		t.Errorf("approval = %+v", a)
	}
	if g, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(g) != 0 || len(d.cfg.dashboards) != 1 {
		t.Error("a pending plan wrote")
	}

	// T1 plan: one confirmation for all, then every change runs.
	t1 := map[string]any{"plan": []any{step("save_goal", goal), step("set_site_search", map[string]any{"site_id": 1, "params": []string{"q"}})}}
	ask := writeCall(t, pat, "apply_config_plan", t1)
	if ask.Status != "confirmation_required" || ask.Tier != "T1" || !strings.HasPrefix(ask.Summary, "Apply 2 changes: ") {
		t.Fatalf("T1 plan = %+v", ask)
	}
	done := writeCall(t, pat, "apply_config_plan", with(t1, "confirm_token", ask.ConfirmToken))
	if done.Status != "done" || len(done.Items) != 2 || done.Items[0].Status != "done" || done.Items[1].Status != "done" {
		t.Fatalf("confirmed plan = %+v", done)
	}

	// A change that fails when it runs (the REST API rejects an unknown metric) stops the plan; what ran is reported.
	failing := map[string]any{"plan": []any{
		step("save_goal", with(goal, "name", "Second")),
		step("save_calculated_metric", map[string]any{"name": "Bad", "op": "ratio", "metric_a": "no_such_metric", "metric_b": "visits", "format": "number"}),
		step("save_funnel", map[string]any{"site_id": 1, "name": "Never", "steps": steps.Steps}),
	}}
	res := writeCall(t, skip, "apply_config_plan", failing)
	if res.Status != "failed" || len(res.Items) != 3 || res.Items[0].Status != "done" || res.Items[1].Status != "failed" ||
		!strings.Contains(res.Items[1].Error, "no_such_metric") || res.Items[2].Status != "not_run" || !strings.Contains(res.Summary, "change 2") {
		t.Errorf("failing plan = %+v", res)
	}
	if g, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(g) != 2 || slices.ContainsFunc(d.cfg.funnels, func(f sites.Funnel) bool { return f.Name == "Never" }) {
		t.Errorf("goals %d, funnels %+v", len(g), d.cfg.funnels)
	}

	// Only config and tracking changes, each with its own arguments only; nothing is planned partly.
	for _, bad := range []any{
		step("create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "x"}),
		step("query", map[string]any{}),
		step("apply_config_plan", map[string]any{"plan": []any{}}),
		step("save_goal", with(goal, "dry_run", true)),
		step("create_site", map[string]any{"name": "x", "domain": "x.example", "timezone": "UTC", "currency": "EUR", "tracking_host": "evil.example"}),
	} {
		if r, text := call(t, skip, "apply_config_plan", map[string]any{"plan": []any{step("save_goal", goal), bad}}); !r.IsError || !strings.Contains(text, "plan[1]") {
			t.Errorf("plan with %v: %v %s", bad, r.IsError, text)
		}
	}
	if r, _ := call(t, skip, "apply_config_plan", map[string]any{"plan": []any{}}); !r.IsError {
		t.Error("empty plan accepted")
	}
	// A propose of a plan: list its changes instead.
	if r, text := call(t, connect(t, url, "agent"), "propose", map[string]any{"title": "x", "rationale": "y",
		"changes": []any{step("apply_config_plan", t1)}}); !r.IsError || !strings.Contains(text, "not a write tool") {
		t.Errorf("propose a plan: %v %s", r.IsError, text)
	}
}

// pagingEngine returns rows 0..total-1 (one number column), at most q.Limit of them.
type pagingEngine struct {
	total int
	got   semantic.Query
}

func (e *pagingEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.got = q
	res := &semantic.Result{Columns: []semantic.Column{{ID: "page", Kind: "dimension", Type: "string"}, {ID: "visitors", Kind: "metric", Type: "number"}}}
	for i := range min(e.total, q.Limit) {
		res.Rows = append(res.Rows, []any{"/p" + string(rune('a'+i%26)), float64(i)})
	}
	return res, nil
}

// TestQueryCursor: query pages with an opaque cursor bound to the caller and the query; pages never overlap.
func TestQueryCursor(t *testing.T) {
	eng := &pagingEngine{total: 2500}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC"}}}, Engine: eng,
		Auth: auth.New(writeVerifier{}, nil)})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "pat")
	q := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-31", "metrics": []string{"visitors"},
		"dimensions": []string{"page"}, "limit": 1000}
	page := func(cs *mcp.ClientSession, args map[string]any) (QueryOutput, string, bool) {
		res, text := call(t, cs, "query", args)
		var out QueryOutput
		_ = json.Unmarshal([]byte(text), &out)
		return out, text, res.IsError
	}
	var seen []float64
	args := q
	for n := 1; ; n++ {
		out, text, isErr := page(cs, args)
		if isErr || n > 5 {
			t.Fatalf("page %d: %s", n, text)
		}
		for _, r := range out.Rows {
			seen = append(seen, r[1].(float64))
		}
		if out.NextCursor == "" {
			break
		}
		args = with(q, "cursor", out.NextCursor)
	}
	if len(seen) != 2500 || seen[0] != 0 || seen[1000] != 1000 || seen[2499] != 2499 {
		t.Errorf("paged %d rows: %v … %v", len(seen), seen[:2], seen[len(seen)-1])
	}
	// The order is total: the default sort made explicit, the dimension as tie-breaker. The last page asked for its rows
	// and one more.
	if !slices.Equal(eng.got.Sort, []semantic.Sort{{Field: "visitors", Desc: true}, {Field: "page"}}) || eng.got.Limit != 3001 {
		t.Errorf("engine query sort %v limit %d", eng.got.Sort, eng.got.Limit)
	}

	first, _, _ := page(cs, q)
	cur := first.NextCursor
	for name, c := range map[string]struct {
		cs   *mcp.ClientSession
		args map[string]any
	}{
		"tampered":        {cs, with(q, "cursor", cur[:len(cur)-3]+"abc")},
		"garbage":         {cs, with(q, "cursor", "x.y")},
		"other query":     {cs, with(q, "cursor", cur, "to", "2026-03-30")},
		"other page size": {cs, with(q, "cursor", cur, "limit", 10)},
		"other principal": {connect(t, srv.URL, "other-pat"), with(q, "cursor", cur)},
	} {
		if _, text, isErr := page(c.cs, c.args); !isErr || !strings.Contains(text, "invalid cursor") {
			t.Errorf("%s: %v %s", name, isErr, text)
		}
	}
}

// TestCursorBound: a cursor never points past maxPagedRows and survives only with the same key, credential and hash.
func TestCursorBound(t *testing.T) {
	tl := tools{confirmKey: []byte("k")}
	p, _ := writeVerifier{}.VerifyToken(t.Context(), "pat")
	c := tl.cursor(p, "h", 9000)
	if n, err := tl.checkCursor(c, p, "h"); err != nil || n != 9000 {
		t.Errorf("cursor = %d %v", n, err)
	}
	if _, err := (tools{confirmKey: []byte("other")}).checkCursor(c, p, "h"); err == nil {
		t.Error("cursor of another key accepted")
	}
	if _, err := tl.checkCursor(tl.cursor(p, "h", maxPagedRows), p, "h"); err == nil {
		t.Error("cursor past maxPagedRows accepted")
	}
	if _, err := tl.checkCursor(tl.confirmToken(p, 1, "query", "h", time.Now().Add(time.Minute)), p, "h"); err == nil {
		t.Error("a confirm token accepted as cursor")
	}
}

// TestOrgStateTools: list_members and list_audit_events are off unless the org's MCP ceiling has members:read and
// audit:read; they mask email addresses and never show client addresses.
func TestOrgStateTools(t *testing.T) {
	url, d, _ := writeServer(t)
	now := time.Now()
	d.cfg.members = []iam.Member{{User: iam.User{ID: 7, Email: "alice@example.com", Name: "Alice", Status: "active", LastLoginAt: &now},
		Role: authz.RoleOwner, HasMFA: true, SiteGrants: []iam.InvitedSiteGrant{{SiteID: 1, Role: authz.SiteRole("site_viewer")}}}}
	d.cfg.audit = []audit.Record{{ID: 3, OccurredAt: now, IP: "203.0.113.7", Event: audit.Event{OrgID: 1, ActorType: "user", ActorID: 7,
		ActorLabel: "alice@example.com", Action: "member.invited", Outcome: "success", UserAgent: "Firefox",
		Details: map[string]any{"email": "bob@example.org", "role": "viewer", "allowed_cidrs": []any{"10.0.0.0/8"}, "ip": "203.0.113.7"}}}}

	for _, tool := range []string{"list_members", "list_audit_events"} {
		if res, text := call(t, connect(t, url, "pat"), tool, map[string]any{}); !res.IsError || !strings.Contains(text, "MCP policy") {
			t.Errorf("%s without the ceiling: %v %s", tool, res.IsError, text)
		}
	}
	tl, _ := connect(t, url, "pat").ListTools(t.Context(), nil)
	for _, tool := range tl.Tools {
		if tool.Name == "list_members" || tool.Name == "list_audit_events" {
			t.Errorf("%s listed without the ceiling", tool.Name)
		}
	}

	cs := connect(t, url, "state")
	res, text := call(t, cs, "list_members", map[string]any{})
	if res.IsError || !strings.Contains(text, `"email":"a***@example.com"`) || strings.Contains(text, "alice@") ||
		!strings.Contains(text, `"name":"Alice"`) || !strings.Contains(text, `"mfa":true`) {
		t.Errorf("list_members = %s", text)
	}
	res, text = call(t, cs, "list_audit_events", map[string]any{"action": "member."})
	if res.IsError || !strings.Contains(text, `"action":"member.invited"`) || !strings.Contains(text, "b***@example.org") ||
		strings.Contains(text, "203.0.113") || strings.Contains(text, "10.0.0.0") || strings.Contains(text, "Firefox") ||
		strings.Contains(text, "alice@") || !strings.Contains(text, `"name":"a***@example.com"`) {
		t.Errorf("list_audit_events = %s", text)
	}
	if res, _ := call(t, cs, "list_audit_events", map[string]any{"credential_type": "session", "credential_id": 1}); !res.IsError {
		t.Error("unknown credential_type accepted")
	}
	if got := iam.MaskEmail("x"); got != "***" {
		t.Errorf("MaskEmail(x) = %q", got)
	}
}
