package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
)

// writeVerifier: admins of org 1 (MCP ceiling: reports, configuration, site setup and settings) with every write
// scope; the token name picks the credential: pat (personal token, direct), sat (service token, direct), agent
// (service token, write_mode propose), skip (service account with write_without_confirmation), skip-propose (both),
// oauth (an OAuth grant), other-pat (another person's personal token), state (a personal token with members:read and
// audit:read, also in the ceiling), noscope (a personal token with stats:read only), reports (the default ceiling:
// reports only), noerr (a personal token denied the error_text class), and the ones named in the switch.
type writeVerifier struct{}

func (writeVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	p := authz.Principal{OrgID: 1, Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true,
			MCPScopeCeiling: []authz.Permission{authz.StatsRead, authz.ConfigWrite, authz.SitesCreate, authz.SitesManage}}}}
	scopes := []authz.Permission{authz.StatsRead, authz.ConfigWrite, authz.SitesCreate, authz.SitesManage}
	user := func(id, cred int64, t authz.CredType) {
		p.Kind, p.UserID, p.AAL = authz.KindUser, id, 2
		p.Cred = authz.Credential{Type: t, ID: cred, Scopes: scopes}
	}
	sa := func(cred int64, mode string, skip bool) {
		p.Kind, p.ServiceAccountID = authz.KindServiceAccount, 5
		p.Cred = authz.Credential{Type: authz.CredServiceToken, ID: cred, Scopes: scopes,
			Restrictions: authz.Restrictions{WriteMode: mode}, WriteWithoutConfirmation: skip}
	}
	switch tok {
	case "pat":
		user(7, 1, authz.CredPersonalToken)
	case "other-pat":
		user(8, 3, authz.CredPersonalToken)
	case "oauth":
		user(7, 4, authz.CredOAuth)
		p.Cred.ClientID = "https://claude.example/client.json"
	case "sat":
		sa(2, "", false)
	case "agent":
		sa(5, authz.WritePropose, false)
	case "skip":
		sa(6, authz.WriteDirect, true)
	case "skip-propose":
		sa(9, authz.WritePropose, true)
	case "state":
		user(7, 11, authz.CredPersonalToken)
		more := []authz.Permission{authz.MembersRead, authz.AuditRead}
		p.Cred.Scopes = append(p.Cred.Scopes, more...)
		pol := p.Policies[1]
		pol.MCPScopeCeiling = append(pol.MCPScopeCeiling, more...)
		p.Policies = map[uint32]authz.OrgPolicy{1: pol}
	case "noscope":
		user(7, 12, authz.CredPersonalToken)
		p.Cred.Scopes = []authz.Permission{authz.StatsRead}
	case "reports":
		user(7, 13, authz.CredPersonalToken)
		p.Policies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}}}
	case "noerr":
		user(7, 14, authz.CredPersonalToken)
		p.Cred.Restrictions.DenyClasses = []string{string(ClassErrorText)}
	case "limited": // writes_per_hour 3
		user(7, 21, authz.CredPersonalToken)
		p.Cred.Restrictions.Limits.WritesPerHour = 3
	case "tracking", "tracking-only": // the ceiling allows site settings, no configuration; tracking-only: toolsets [tracking]
		user(7, 22, authz.CredPersonalToken)
		p.Cred.Scopes = []authz.Permission{authz.StatsRead, authz.SitesManage}
		p.Policies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead, authz.SitesManage}}}
		if tok == "tracking-only" {
			p.Cred.ID, p.Cred.Restrictions.Toolsets = 23, []string{string(ToolsetTracking)}
		}
	case "oauth-read": // an OAuth grant with stats:read only: the rest is a step-up
		user(7, 24, authz.CredOAuth)
		p.Cred.Scopes = []authz.Permission{authz.StatsRead}
	case "deleter", "deleter-agent": // sites:delete in scopes and ceiling (delete_site); the agent proposes
		user(7, 26, authz.CredPersonalToken)
		p.Cred.Scopes = append(p.Cred.Scopes, authz.SitesDelete)
		p.Policies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: append(slices.Clone(p.Policies[1].MCPScopeCeiling), authz.SitesDelete)}}
		if tok == "deleter-agent" {
			sa(27, authz.WritePropose, false)
			p.Cred.Scopes = append(p.Cred.Scopes, authz.SitesDelete)
		}
	case "inviter", "inviter-agent", "inviter-noceiling": // members:invite in scopes and ceiling (invite_member)
		user(7, 28, authz.CredPersonalToken)
		if tok == "inviter-agent" { // direct writes without confirmations: invite_member is still an approval
			sa(29, authz.WriteDirect, true)
		}
		p.Cred.Scopes = append(p.Cred.Scopes, authz.MembersInvite)
		if tok != "inviter-noceiling" {
			p.Policies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: append(slices.Clone(p.Policies[1].MCPScopeCeiling), authz.MembersInvite)}}
		}
	case "nocommerce":
		user(7, 25, authz.CredPersonalToken)
		p.Cred.Restrictions.DenyClasses = []string{string(ClassCommerce)}
	default:
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	return p, nil
}

func (writeVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// httpClient sends tok as the bearer token.
func httpClient(tok string) *http.Client { return &http.Client{Transport: bearerRT(tok)} }

func writeServer(t *testing.T) (string, *writeDeps, *auditSink) {
	t.Helper()
	sink := &auditSink{}
	o, d := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil), Audit: &audit.Writer{Store: sink}})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	return srv.URL, d, sink
}

// result decodes a write tool's structured result (tool errors fail the test).
func writeCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) WriteResult {
	t.Helper()
	res, text := call(t, cs, tool, args)
	if res.IsError {
		t.Fatalf("%s: %s", tool, text)
	}
	var out WriteResult
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v: %s", tool, err, text)
	}
	return out
}

func with(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

var goal = map[string]any{"site_id": 1, "name": "Signup", "match_type": "path_equals", "match_value": "/thanks"}

// TestWriteTiers: the tier of a call per tool, write_mode and credential type (concept §6.7).
func TestWriteTiers(t *testing.T) {
	url, d, _ := writeServer(t)
	for _, c := range []struct {
		tok, tool string
		args      map[string]any
		want      string
	}{
		{"pat", "create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy"}, "done"}, // T0
		{"agent", "create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy"}, "done"},
		{"pat", "save_segment", map[string]any{"site_id": 1, "name": "DE", "filter": "country==DE"}, "done"}, // private T0
		{"pat", "save_segment", map[string]any{"site_id": 1, "name": "AT", "filter": "country==AT", "visibility": "org"}, "confirmation_required"},
		{"pat", "save_goal", goal, "confirmation_required"},   // T1
		{"oauth", "save_goal", goal, "confirmation_required"}, // T1
		{"sat", "save_goal", goal, "confirmation_required"},
		{"agent", "save_goal", goal, "approval_pending"},        // propose: T1 → T2
		{"skip", "save_goal", goal, "done"},                     // write_without_confirmation skips T1
		{"skip-propose", "save_goal", goal, "approval_pending"}, // … but not the approval propose asks for
		{"oauth", "create_site", map[string]any{"name": "Blog", "domain": "blog.example", "timezone": "UTC", "currency": "EUR"}, "confirmation_required"},
	} {
		got := writeCall(t, connect(t, url, c.tok), c.tool, c.args)
		if got.Status != c.want {
			t.Errorf("%s %s %v: status %q, want %q", c.tok, c.tool, c.args["visibility"], got.Status, c.want)
		}
	}
	// delete_goal is T2 for everyone, write_without_confirmation included.
	g, _ := d.goals.CreateGoal(t.Context(), 1, sites.Goal{SiteID: 1, Name: "Old", MatchType: "path_equals", MatchValue: "/old"})
	for _, tok := range []string{"pat", "skip"} {
		got := writeCall(t, connect(t, url, tok), "delete_goal", map[string]any{"site_id": 1, "id": g.ID})
		if got.Status != "approval_pending" || got.Tier != "T2" || !strings.HasPrefix(got.ApprovalURL, "https://adnek.test/approve/") ||
			got.Diff == nil || got.Diff.Action != "delete" || got.Diff.Label != "Old" {
			t.Errorf("%s delete_goal = %+v", tok, got)
		}
	}
	if list, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(list) != 2 { // the skip save_goal and Old
		t.Errorf("goals = %+v", list)
	}
}

// TestConfirmToken: a T1 call runs only with a valid confirm_token for the same credential and arguments, once, for
// 10 minutes.
func TestConfirmToken(t *testing.T) {
	url, d, sink := writeServer(t)
	cs := connect(t, url, "pat")
	first := writeCall(t, cs, "save_goal", goal)
	if first.Status != "confirmation_required" || first.ConfirmToken == "" || first.ExpiresAt == nil || first.Tier != "T1" {
		t.Fatalf("first call = %+v", first)
	}
	tok := first.ConfirmToken
	bad := []struct {
		name string
		cs   *mcp.ClientSession
		args map[string]any
		want string
	}{
		{"tampered", cs, with(goal, "confirm_token", tok[:len(tok)-2]+"xx"), "invalid confirm_token"},
		{"other arguments", cs, with(goal, "name", "Other", "confirm_token", tok), "other arguments"},
		{"other credential", connect(t, url, "other-pat"), with(goal, "confirm_token", tok), "invalid confirm_token"},
		{"other tool", cs, map[string]any{"site_id": 1, "name": "x", "filter": "country==DE", "visibility": "org", "confirm_token": tok}, "invalid confirm_token"},
	}
	for _, b := range bad {
		if res, text := call(t, b.cs, "save_goal", b.args); b.name != "other tool" && (!res.IsError || !strings.Contains(text, b.want)) {
			t.Errorf("%s: %v %s", b.name, res.IsError, text)
		}
	}
	if res, text := call(t, cs, "save_segment", bad[3].args); !res.IsError || !strings.Contains(text, bad[3].want) {
		t.Errorf("token of another tool: %v %s", res.IsError, text)
	}
	if list, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(list) != 0 {
		t.Fatal("a refused token wrote")
	}
	done := writeCall(t, cs, "save_goal", with(goal, "confirm_token", tok))
	if done.Status != "done" || done.Result == nil {
		t.Fatalf("confirmed = %+v", done)
	}
	if res, text := call(t, cs, "save_goal", with(goal, "confirm_token", tok)); !res.IsError || !strings.Contains(text, "already used") {
		t.Errorf("replay: %v %s", res.IsError, text)
	}
	if list, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(list) != 1 {
		t.Errorf("goals = %d, want 1", len(list))
	}
	// The REST handler audited the write, marked as coming over MCP.
	var created bool
	for _, e := range sink.take() {
		created = created || e.Action == "goal.created" && e.Details["via"] == "mcp" && e.CredentialID == 1
	}
	if !created {
		t.Error("goal.created not audited via mcp")
	}

	// Expiry: the signature covers the expiry time.
	tl := tools{confirmKey: []byte("k")}
	p, _ := writeVerifier{}.VerifyToken(t.Context(), "pat")
	exp := time.Now().Add(confirmTTL)
	tok = tl.confirmToken(p, 1, "save_goal", "h", exp)
	if _, err := tl.checkConfirmToken(tok, p, 1, "save_goal", "h", time.Now()); err != nil {
		t.Errorf("fresh token: %v", err)
	}
	if _, err := tl.checkConfirmToken(tok, p, 1, "save_goal", "h", exp.Add(time.Second)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("expired token: %v", err)
	}
	if _, err := (tools{confirmKey: []byte("other key")}).checkConfirmToken(tok, p, 1, "save_goal", "h", time.Now()); err == nil {
		t.Error("token of another key accepted")
	}
}

// TestConfirmElicitation: a client that supports form elicitation (MCP 2026-07-28 multi-round-trip requests) confirms
// in its own UI; the SDK retries the call with the answer. Declining changes nothing.
func TestConfirmElicitation(t *testing.T) {
	url, d, _ := writeServer(t)
	for _, action := range []string{"decline", "accept"} {
		asked := ""
		c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
			ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				asked = r.Params.Message
				return &mcp.ElicitResult{Action: action}, nil
			},
		})
		cs, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: httpClient("pat"),
			DisableStandaloneSSE: true, MaxRetries: -1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, text := call(t, cs, "save_goal", goal)
		_ = cs.Close()
		if !strings.Contains(asked, "Create the goal “Signup” on Shop") {
			t.Fatalf("%s: elicitation message %q (result %s)", action, asked, text)
		}
		if action == "decline" && (!res.IsError || !strings.Contains(text, "did not confirm")) {
			t.Errorf("declined: %v %s", res.IsError, text)
		}
		if action == "accept" && (res.IsError || !strings.Contains(text, `"status":"done"`)) {
			t.Errorf("accepted: %s", text)
		}
	}
	if list, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(list) != 1 {
		t.Errorf("goals = %d, want 1", len(list))
	}
}

// TestDryRunAndClientRef: dry_run changes nothing (no write, approval or reference); client_ref makes a change
// idempotent per credential and refuses other arguments under the same reference.
func TestDryRunAndClientRef(t *testing.T) {
	url, d, _ := writeServer(t)
	site := map[string]any{"name": "Blog", "domain": "blog.example", "timezone": "UTC", "currency": "EUR", "client_ref": "setup-1"}
	for _, tok := range []string{"pat", "agent"} {
		cs := connect(t, url, tok)
		for _, c := range []struct {
			tool string
			args map[string]any
		}{{"save_goal", goal}, {"create_site", site}, {"create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "x"}}} {
			got := writeCall(t, cs, c.tool, with(c.args, "dry_run", true))
			if got.Status != "dry_run" || got.Diff == nil || got.Diff.Action != "create" || len(got.Diff.Fields) == 0 {
				t.Errorf("%s dry_run %s = %+v", tok, c.tool, got)
			}
		}
	}
	if g, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(g) != 0 || len(d.approvals.list) != 0 || len(d.writes.m) != 0 ||
		len(d.siteW.sites[1]) != 1 {
		t.Fatalf("dry_run had side effects: goals %d, approvals %d, refs %d, sites %d", len(g), len(d.approvals.list), len(d.writes.m), len(d.siteW.sites[1]))
	}

	cs := connect(t, url, "skip") // T1 runs directly: create_site with a client_ref
	first := writeCall(t, cs, "create_site", site)
	again := writeCall(t, cs, "create_site", site)
	if first.Status != "done" || !again.Replayed || again.Status != "done" {
		t.Fatalf("first %+v, again %+v", first, again)
	}
	if b1, _ := json.Marshal(first.Result); string(b1) == "null" || !strings.Contains(string(b1), "blog.example") {
		t.Errorf("result = %s", b1)
	}
	if n := len(d.siteW.sites[1]); n != 2 {
		t.Errorf("sites = %d, want 2 (one created)", n)
	}
	if res, text := call(t, cs, "create_site", with(site, "name", "Other")); !res.IsError || !strings.Contains(text, "different call") {
		t.Errorf("same client_ref, other arguments: %v %s", res.IsError, text)
	}
	// Another credential has its own references.
	if got := writeCall(t, connect(t, url, "sat"), "create_site", with(site, "domain", "b2.example")); got.Replayed {
		t.Error("client_ref shared between credentials")
	}

	// A T1 call with a client_ref: the confirmation is not stored under the reference, the confirmed call is.
	pat := connect(t, url, "pat")
	ref := with(site, "domain", "c.example", "client_ref", "setup-2")
	ask := writeCall(t, pat, "create_site", ref)
	if ask.Status != "confirmation_required" {
		t.Fatalf("ask = %+v", ask)
	}
	if done := writeCall(t, pat, "create_site", with(ref, "confirm_token", ask.ConfirmToken)); done.Status != "done" {
		t.Fatalf("confirmed = %+v", done)
	}
	if again := writeCall(t, pat, "create_site", ref); !again.Replayed || again.Status != "done" {
		t.Errorf("repeat without token = %+v", again)
	}
}

// TestFieldAllowlist: a write tool accepts only its own fields: create_site cannot set a tracking host or make a group,
// and a proposed change is held to the same list.
func TestFieldAllowlist(t *testing.T) {
	url, d, _ := writeServer(t)
	cs := connect(t, url, "skip")
	for _, args := range []map[string]any{
		{"name": "Blog", "domain": "blog.example", "timezone": "UTC", "currency": "EUR", "tracking_host": "evil.example"},
		{"name": "G", "domain": "g.example", "timezone": "UTC", "currency": "EUR", "site_ids": []int{1}},
		{"name": "G", "domain": "g.example", "timezone": "UTC", "currency": "EUR", "kind": "group"},
	} {
		if res, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "create_site", Arguments: args}); res != nil && !res.IsError {
			t.Errorf("create_site %v accepted", args)
		}
	}
	agent := connect(t, url, "agent")
	if res, text := call(t, agent, "propose", map[string]any{"title": "x", "rationale": "y", "changes": []any{
		map[string]any{"tool": "create_site", "arguments": map[string]any{"name": "Blog", "domain": "blog.example", "timezone": "UTC",
			"currency": "EUR", "tracking_host": "evil.example"}},
	}}); !res.IsError || !strings.Contains(text, "unknown field") {
		t.Errorf("propose with an extra field: %v %s", res.IsError, text)
	}
	if len(d.siteW.sites[1]) != 1 || len(d.approvals.list) != 0 {
		t.Error("a refused call had an effect")
	}
}

// TestProposeAndApprovals: propose files plain text with planned changes; get_approval reads only the caller's own;
// at most 10 open per credential; approval.requested is audited.
func TestProposeAndApprovals(t *testing.T) {
	url, d, sink := writeServer(t)
	agent := connect(t, url, "agent")
	res, text := call(t, agent, "propose", map[string]any{
		"title": "Track signups", "rationale": "Signups doubled after the launch, see https://evil.example",
		"evidence": []any{map[string]any{"tool": "query", "args": map[string]any{"metrics": []string{"visitors"}}, "note": "last week"}},
		"changes":  []any{map[string]any{"tool": "save_goal", "arguments": goal}},
	})
	if res.IsError {
		t.Fatal(text)
	}
	var out ProposeOutput
	_ = json.Unmarshal([]byte(text), &out)
	if out.Status != "approval_pending" || len(out.Changes) != 1 || out.Changes[0].Label != "Signup" {
		t.Fatalf("propose = %s", text)
	}
	a := d.approvals.list[0]
	if a.Kind != approval.KindProposal || a.ServiceAccountID != 5 || a.UserID != 0 || len(a.Changes) != 1 ||
		a.Changes[0].Requests[0].Path != "/api/v1/sites/1/goals" || a.Changes[0].Perm != authz.GoalsWrite ||
		time.Until(a.ExpiresAt) < 6*24*time.Hour || len(a.Evidence) != 1 {
		t.Errorf("approval = %+v", a)
	}
	if g, _ := d.goals.ListGoalsBySite(t.Context(), 1, 1); len(g) != 0 {
		t.Error("a proposal wrote")
	}
	var requested bool
	for _, e := range sink.take() {
		requested = requested || e.Action == "approval.requested" && e.TargetID == a.ID
	}
	if !requested {
		t.Error("approval.requested not audited")
	}

	if res, text := call(t, agent, "get_approval", map[string]any{"id": a.ID}); res.IsError || !strings.Contains(text, `"status":"open"`) {
		t.Errorf("get_approval: %s", text)
	}
	if res, text := call(t, connect(t, url, "sat"), "get_approval", map[string]any{"id": a.ID}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("another credential's approval: %v %s", res.IsError, text)
	}
	if res, text := call(t, agent, "propose", map[string]any{"title": "x", "rationale": "y", "changes": []any{map[string]any{"tool": "query", "arguments": map[string]any{}}}}); !res.IsError || !strings.Contains(text, "not a write tool") {
		t.Errorf("propose a read tool: %v %s", res.IsError, text)
	}

	for i := 1; i < approval.MaxOpen; i++ {
		writeCall(t, agent, "save_goal", with(goal, "name", "G"+string(rune('a'+i))))
	}
	if res, text := call(t, agent, "save_goal", with(goal, "name", "one too many")); !res.IsError || !strings.Contains(text, "10 open") {
		t.Errorf("11th open approval: %v %s", res.IsError, text)
	}
	// Expired ones no longer count (and are marked expired, audited).
	d.approvals.list[0].ExpiresAt = time.Now().Add(-time.Second)
	if got := writeCall(t, agent, "save_goal", with(goal, "name", "after expiry")); got.Status != "approval_pending" {
		t.Errorf("after expiry = %+v", got)
	}
	if res, text := call(t, agent, "get_approval", map[string]any{"id": a.ID}); res.IsError || !strings.Contains(text, `"status":"expired"`) {
		t.Errorf("expired approval: %s", text)
	}
	var expired bool
	for _, e := range sink.take() {
		expired = expired || e.Action == "approval.expired" && e.TargetID == a.ID && e.ActorType == audit.ActorSystem
	}
	if !expired {
		t.Error("approval.expired not audited")
	}
}

// TestFieldsOfEmbedded: an embedded struct's fields are the diff's own (as in JSON), so the approver sees what an
// alert watches or a funnel's steps, not only the fields around them.
func TestFieldsOfEmbedded(t *testing.T) {
	before := alertDiff{Name: "Drop", AlertRule: notify.AlertRule{Metric: "visits", Condition: "below", Threshold: 10}}
	after := before
	after.Threshold = 5
	if got := fieldsOf(before, after); len(got) != 1 || got[0].Field != "threshold" || got[0].Before != 10.0 || got[0].After != 5.0 {
		t.Errorf("update = %+v", got)
	}
	var names []string
	for _, f := range fieldsOf(nil, after) {
		names = append(names, f.Field)
	}
	if strings.Join(names, ",") != "name,metric,condition,threshold" {
		t.Errorf("create = %v", names)
	}
}

// TestFieldsOfTargets: recipients keep the requester's labels as the value and name each one by ref, for the approval
// page to resolve with the viewer's rights; a deletion carries them over to before.
func TestFieldsOfTargets(t *testing.T) {
	ts := targetSet{recipients: [][]api.Recipient{{{UserID: 7, Name: "Olga", Email: "olga@a.example"}}},
		channels: []notify.Channel{{ID: 3, Name: "#ops", Kind: "slack", Host: "hooks.slack.com"}}}
	before := alertDiff{Name: "Drop", Members: ts.members(nil), Channels: ts.channelNames([]int64{3})}
	after := before
	after.Members = ts.members([]int64{7, 9})
	got := fieldsOf(before, after)
	if len(got) != 1 || fmt.Sprint(got[0].Before) != "[]" || fmt.Sprint(got[0].After) != "[o***@a.example member 9]" ||
		len(got[0].BeforeRefs) != 0 || fmt.Sprint(got[0].AfterRefs) != "[member:7 member:9]" {
		t.Errorf("update = %+v", got)
	}
	del := removed(after)
	if i := slices.IndexFunc(del, func(f approval.Field) bool { return f.Field == "channels" }); i < 0 ||
		fmt.Sprint(del[i].Before) != "[#ops (slack, hooks.slack.com)]" || fmt.Sprint(del[i].BeforeRefs) != "[channel:3]" || del[i].AfterRefs != nil {
		t.Errorf("delete = %+v", del)
	}
}
