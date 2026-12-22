package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// The write machinery's guarantees around planning, counting and releasing (MCP concept §6.7, §7, §10 risk 4).

func step(tool string, args map[string]any) any {
	return map[string]any{"tool": tool, "arguments": args}
}

// TestSegmentVisibility: changing a segment without visibility keeps it (a shared one stays shared, at T1); the
// segment must belong to the site the call names.
func TestSegmentVisibility(t *testing.T) {
	o, d := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop"}, {ID: 2, OrgID: 1, Name: "Blog"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil)})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	s := seedConfig(t, d)
	skip := connect(t, srv.URL, "skip")
	args := map[string]any{"site_id": 1, "id": s.segment, "name": "Germany 2", "filter": "country==DE"}
	dry := writeCall(t, connect(t, srv.URL, "pat"), "save_segment", with(args, "dry_run", true))
	if dry.Tier != "T1" || slices.ContainsFunc(dry.Diff.Fields, func(f approval.Field) bool { return f.Field == "visibility" }) {
		t.Errorf("dry_run = %+v", dry)
	}
	if got := writeCall(t, skip, "save_segment", args); got.Status != "done" {
		t.Fatalf("save_segment = %+v", got)
	}
	if g := d.segments.list[0]; g.Name != "Germany 2" || g.Visibility != sites.SegmentOrg {
		t.Errorf("segment = %+v", g)
	}
	if res, text := call(t, skip, "save_segment", with(args, "site_id", 2)); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("segment of site 1 changed through site 2: %v %s", res.IsError, text)
	}
}

// TestEffectiveTiers: get_access reports the tiers the caller's calls run at, not the tools' base tiers.
func TestEffectiveTiers(t *testing.T) {
	url, _, _ := writeServer(t)
	for tok, want := range map[string][]string{
		"pat":   {"T0", "T1", "T2"},
		"agent": {"T0", "T2"}, // write_mode propose: confirmations become approvals
		"skip":  {"T0", "T2"}, // write_without_confirmation: no confirmations
	} {
		res, text := call(t, connect(t, url, tok), "get_access", map[string]any{})
		var a AccessOutput
		if err := json.Unmarshal([]byte(text), &a); res.IsError || err != nil {
			t.Fatalf("%s: %s", tok, text)
		}
		slices.Sort(a.Tiers)
		if !slices.Equal(a.Tiers, want) {
			t.Errorf("%s tiers = %v, want %v", tok, a.Tiers, want)
		}
	}
}

// TestWritesBudget: writes_per_hour counts changes that run or wait for an approval, a plan by its changes; dry runs
// and confirmation round trips are free.
func TestWritesBudget(t *testing.T) {
	url, _, _ := writeServer(t)
	cs := connect(t, url, "limited")
	for range 3 {
		writeCall(t, cs, "save_goal", with(goal, "dry_run", true))
	}
	ask := writeCall(t, cs, "save_goal", goal)
	if done := writeCall(t, cs, "save_goal", with(goal, "confirm_token", ask.ConfirmToken)); done.Status != "done" {
		t.Fatalf("confirmed = %+v", done)
	}
	plan := map[string]any{"plan": []any{step("save_goal", with(goal, "name", "B")), step("save_goal", with(goal, "name", "C"))}}
	ask = writeCall(t, cs, "apply_config_plan", plan)
	if done := writeCall(t, cs, "apply_config_plan", with(plan, "confirm_token", ask.ConfirmToken)); done.Status != "done" {
		t.Fatalf("plan = %+v", done)
	}
	if res, text := call(t, cs, "create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "x"}); !res.IsError ||
		!strings.Contains(text, "changes per hour") {
		t.Errorf("fourth change: %v %s", res.IsError, text)
	}
	if res, text := call(t, cs, "save_goal", with(goal, "name", "D", "dry_run", true)); res.IsError {
		t.Errorf("dry_run over the budget: %s", text)
	}
}

// TestTrackingPlan: apply_config_plan is offered to a caller who may change tracking settings only (ceiling and
// toolsets), and each change still needs its own permission.
func TestTrackingPlan(t *testing.T) {
	url, d, _ := writeServer(t)
	plan := map[string]any{"plan": []any{step("set_site_search", map[string]any{"site_id": 1, "params": []string{"q"}})}}
	for _, tok := range []string{"tracking", "tracking-only"} {
		cs := connect(t, url, tok)
		tl, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(tl.Tools, func(x *mcp.Tool) bool { return x.Name == "apply_config_plan" }) {
			t.Errorf("%s: apply_config_plan not listed", tok)
		}
		ask := writeCall(t, cs, "apply_config_plan", plan)
		if done := writeCall(t, cs, "apply_config_plan", with(plan, "confirm_token", ask.ConfirmToken)); done.Status != "done" {
			t.Errorf("%s: plan = %+v", tok, done)
		}
		if res, text := call(t, cs, "apply_config_plan", map[string]any{"plan": []any{step("save_goal", goal)}}); !res.IsError ||
			!strings.Contains(text, "plan[0]") {
			t.Errorf("%s: a goal in a tracking plan: %v %s", tok, res.IsError, text)
		}
	}
	if !slices.Equal(d.cfg.search[1], []string{"q"}) {
		t.Errorf("site search = %v", d.cfg.search[1])
	}
}

// TestPlanStepUp: an OAuth client whose grant lacks a step's scope is asked for exactly the scopes of the plan's
// changes.
func TestPlanStepUp(t *testing.T) {
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop"}}}, Engine: &fakeEngine{},
		Auth: auth.New(writeVerifier{}, nil), OAuth: challenger{}})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"apply_config_plan","arguments":{"plan":[` +
		`{"tool":"set_site_search","arguments":{"site_id":1,"params":["q"]}}]}}}`
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer oauth-read")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	ch, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if resp.StatusCode != http.StatusForbidden || len(ch) != 1 || ch[0].Params["scope"] != string(authz.SitesManage) {
		t.Errorf("plan step-up = %d %+v", resp.StatusCode, ch)
	}
}

// TestPlanAudit: a plan that fails part-way is audited as a failure, not as a success.
func TestPlanAudit(t *testing.T) {
	url, _, sink := writeServer(t)
	failing := map[string]any{"plan": []any{
		step("save_goal", goal),
		step("save_calculated_metric", map[string]any{"name": "Bad", "op": "ratio", "metric_a": "no_such_metric", "metric_b": "visits", "format": "number"}),
	}}
	if res := writeCall(t, connect(t, url, "skip"), "apply_config_plan", failing); res.Status != "failed" {
		t.Fatalf("plan = %+v", res)
	}
	var outcome string
	for _, e := range sink.calls() {
		if e.TargetID == "apply_config_plan" {
			outcome = e.Outcome
		}
	}
	if outcome != audit.Failure {
		t.Errorf("mcp.tool_called outcome = %q, want failure", outcome)
	}
}

// TestPlanValidation: a change is checked against the REST schema of its request when it is planned, so dry_run, a
// confirmation or an approval never show a change that cannot run.
func TestPlanValidation(t *testing.T) {
	url, d, _ := writeServer(t)
	pat, agent := connect(t, url, "pat"), connect(t, url, "agent")
	bad := with(goal, "match_type", "bogus")
	for name, c := range map[string]struct {
		cs   *mcp.ClientSession
		tool string
		args map[string]any
	}{
		"dry_run":  {pat, "save_goal", with(bad, "dry_run", true)},
		"confirm":  {pat, "save_goal", bad},
		"approval": {agent, "save_goal", bad},
		"plan":     {pat, "apply_config_plan", map[string]any{"plan": []any{step("save_goal", goal), step("save_goal", bad)}}},
		"propose":  {agent, "propose", map[string]any{"title": "x", "rationale": "y", "changes": []any{step("save_goal", bad)}}},
		"site":     {pat, "create_site", map[string]any{"name": "Blog", "domain": "blog.example", "timezone": "UTC", "currency": "euro"}},
	} {
		if res, text := call(t, c.cs, c.tool, c.args); !res.IsError || !strings.Contains(text, "invalid") {
			t.Errorf("%s: %v %s", name, res.IsError, text)
		}
	}
	if len(d.approvals.list) != 0 {
		t.Errorf("an invalid change was filed: %+v", d.approvals.list)
	}
}

// TestPartialChange: a change of several requests that fails part-way says what ran (update_site: the site settings
// changed, the privacy settings did not).
func TestPartialChange(t *testing.T) {
	url, d, _ := writeServer(t)
	d.cfg.privErr = errors.New("disk full")
	res, text := call(t, connect(t, url, "skip"), "update_site", map[string]any{"site_id": 1, "name": "Shop 2", "excluded_query_params": []string{"gclid"}})
	if !res.IsError || !strings.Contains(text, "partly done") || !strings.Contains(text, "/privacy") {
		t.Errorf("partial update_site: %v %s", res.IsError, text)
	}
}

// TestReplan: an approved change is planned again at approval time, as the requester and the approver together: a
// privacy list someone changed since gives another diff (or no plan at all), and narrower requester restrictions
// refuse it.
func TestReplan(t *testing.T) {
	url, d, _ := writeServer(t)
	agent := connect(t, url, "agent")
	writeCall(t, agent, "update_site", map[string]any{"site_id": 1, "excluded_query_params": []string{"gclid"}})
	writeCall(t, agent, "set_site_search", map[string]any{"site_id": 1, "params": []string{"q", "s"}})
	if len(d.approvals.list) != 2 {
		t.Fatalf("approvals = %+v", d.approvals.list)
	}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC", Currency: "EUR"}}}})
	o.API, o.State, o.Goals, o.Segments = d.api, d.cfg, d.goals, d.segments
	replan := Replanner(o)
	approver, _ := writeVerifier{}.VerifyToken(t.Context(), "pat")
	approver.Cred = authz.Credential{Type: authz.CredSession}
	requester, _ := writeVerifier{}.VerifyToken(t.Context(), "agent")
	requester.Via = authz.ViaMCP
	run := approver
	run.Agent = &requester
	ctx := context.Background()
	site, search := d.approvals.list[0].Changes[0], d.approvals.list[1].Changes[0]

	same, err := replan(ctx, run, site)
	if err != nil || !approval.SameDiff(same.Diff, site.Diff) {
		t.Fatalf("unchanged replan = %+v, %v", same, err)
	}
	// Reading the state fails: retry later, never stale (the approval stays open).
	d.cfg.readErr = errors.New("pg down")
	if _, err := replan(ctx, run, site); !errors.Is(err, approval.ErrUnavailable) || errors.Is(err, approval.ErrStale) {
		t.Errorf("storage failure: %v, want ErrUnavailable", err)
	}
	d.cfg.readErr = nil
	// An admin excluded fbclid in the meantime: the planned list would remove it.
	d.cfg.privacy = map[uint32]sites.Privacy{1: {ExcludedQueryParams: []string{"fbclid"}}}
	if _, err := replan(ctx, run, site); !errors.Is(err, approval.ErrStale) {
		t.Errorf("privacy changed since: %v", err)
	}
	// The search parameters changed since: another diff.
	d.cfg.search = map[uint32][]string{1: {"k"}}
	if c, err := replan(ctx, run, search); err != nil || approval.SameDiff(c.Diff, search.Diff) {
		t.Errorf("search changed since: %+v %v", c.Diff, err)
	}
	// The requester's connection is read-only now.
	requester.Cred.Restrictions.WriteMode = authz.WriteRead
	if _, err := replan(ctx, run, search); err == nil || errors.Is(err, approval.ErrStale) || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("read-only requester: %v", err)
	}
}

// API-3: a plan that reads through the REST API (t.get) and meets a transient failure (500, 503, 429) reports it as
// unavailable, which Replanner turns into approval.ErrUnavailable (the approval stays open), never ErrStale.
func TestDispatchedReadUnavailable(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"title":"`+http.StatusText(status)+`"}`)
		})
		var out any
		err := tools{o: Options{API: h}}.get(t.Context(), authz.Principal{}, "/api/v1/orgs/1/notification-channels", &out)
		var ue unavailable
		if !errors.As(err, &ue) {
			t.Errorf("%d: %v, want unavailable", status, err)
		}
	}
}
