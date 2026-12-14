package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type auditSink struct {
	mu     sync.Mutex
	events []audit.Event
}

func (s *auditSink) InsertAuditEvent(_ context.Context, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	return nil
}

// take returns and clears the events other than mcp.tool_called.
func (s *auditSink) take() []audit.Event { return s.drain(false) }

// calls returns and clears the mcp.tool_called events.
func (s *auditSink) calls() []audit.Event { return s.drain(true) }

func (s *auditSink) drain(calls bool) []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out, keep []audit.Event
	for _, e := range s.events {
		if (e.Action == ToolCalledAction) == calls {
			out = append(out, e)
		} else {
			keep = append(keep, e)
		}
	}
	s.events = keep
	return out
}

// visitsVerifier: a service token of org 1 with visits:read and visitor data.
type visitsVerifier struct{}

func (visitsVerifier) VerifyToken(context.Context, string) (authz.Principal, error) {
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 1,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: []authz.Permission{authz.StatsRead, authz.VisitsRead}},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin, VisitorData: true}}}, Policies: testPolicies}, nil
}

func (visitsVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// TestVisitorLevelAudited: query and run_funnel write a visits.read audit event when they group or filter by a
// visitor-level dimension, as REST does, and none for aggregate reads.
func TestVisitorLevelAudited(t *testing.T) {
	sink := &auditSink{}
	steps := []sites.FunnelStep{{Type: "path_equals", Value: "/"}}
	run := func(context.Context, semantic.Scope, sites.FunnelDefinition, semantic.FunnelRun) (*semantic.FunnelResult, error) {
		return &semantic.FunnelResult{Unit: "visits"}, nil
	}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, VisitorLogEnabled: true}}}, Engine: &fakeEngine{},
		Auth: auth.New(visitsVerifier{}, nil), Audit: &audit.Writer{Store: sink}, RunFunnel: run,
		Funnels: fakeFunnelStore{{ID: 5, OrgID: 1, SiteID: 1, FunnelDefinition: sites.FunnelDefinition{Steps: steps}}}}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "visits")
	byUser := []map[string]any{{"dimension": "user_id", "op": "eq", "values": []string{"x"}}}

	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	if res, text := call(t, cs, "query", q); res.IsError {
		t.Fatalf("aggregate query: %s", text)
	}
	if ev := sink.take(); len(ev) != 0 {
		t.Errorf("aggregate query audited: %+v", ev)
	}
	q["dimensions"] = []string{"user_id"}
	if res, text := call(t, cs, "query", q); res.IsError {
		t.Fatalf("visitor-level query: %s", text)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].Action != "visits.read" || ev[0].TargetType != "query" || ev[0].OrgID != 1 ||
		ev[0].ActorType != audit.ActorServiceAccount || ev[0].CredentialID != 10 {
		t.Errorf("visitor-level query audit = %+v", ev)
	}

	f := map[string]any{"site_id": 1, "funnel_id": 5, "from": "2026-03-01", "to": "2026-03-31"}
	if res, text := call(t, cs, "run_funnel", f); res.IsError {
		t.Fatalf("aggregate funnel: %s", text)
	}
	if ev := sink.take(); len(ev) != 0 {
		t.Errorf("aggregate funnel audited: %+v", ev)
	}
	f["filters"] = byUser
	if res, text := call(t, cs, "run_funnel", f); res.IsError {
		t.Fatalf("visitor-level funnel: %s", text)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].Action != "visits.read" || ev[0].TargetType != "funnel" {
		t.Errorf("visitor-level funnel audit = %+v", ev)
	}
}

// TestToolCalled: every tools/call writes one mcp.tool_called entry (reads included) with tool, class, sites, rows,
// argument hash, outcome and the request id; write tools also log their arguments, free text redacted.
func TestToolCalled(t *testing.T) {
	sink := &auditSink{}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}, Engine: &fakeEngine{},
		Auth: auth.New(policyVerifier{}, nil), Explore: &fakeExplore{}, Audit: &audit.Writer{Store: sink}})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "sat-write")
	one := func(what string) audit.Event {
		t.Helper()
		ev := sink.calls()
		if len(ev) != 1 {
			t.Fatalf("%s: %d mcp.tool_called entries: %+v", what, len(ev), ev)
		}
		return ev[0]
	}

	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	call(t, cs, "query", q)
	e := one("query")
	d := e.Details
	if e.Action != ToolCalledAction || e.TargetID != "query" || e.OrgID != 1 || e.SiteID != 1 || e.Outcome != audit.Success ||
		e.CredentialID != 2 || e.ActorType != audit.ActorServiceAccount || e.RequestID == "" || !e.IP.IsValid() ||
		d["tool"] != "query" || fmt.Sprint(d["classes"]) != "[aggregate]" || d["rows"] != 1 || d["args_hash"] == "" || d["args"] != nil {
		t.Errorf("query entry = %+v", e)
	}
	call(t, cs, "query", map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors", "revenue"}})
	if e := one("query of revenue"); fmt.Sprint(e.Details["classes"]) != "[aggregate commerce]" {
		t.Errorf("query of revenue: classes %v, want the commerce its metric read", e.Details["classes"])
	}
	hash := d["args_hash"]
	call(t, cs, "query", map[string]any{"metrics": []string{"visitors"}, "to": "2026-01-31", "from": "2026-01-01", "site_ids": []int{1}})
	if e := one("query again"); e.Details["args_hash"] != hash {
		t.Errorf("same arguments, other order: hash %v, want %v", e.Details["args_hash"], hash)
	}

	q["site_ids"] = []int{2}
	call(t, cs, "query", q)
	if e := one("other org's site"); e.Outcome != audit.Denied {
		t.Errorf("other org's site: outcome %q", e.Outcome)
	}
	q["site_ids"], q["metrics"] = []int{1}, []string{"bogus"}
	call(t, cs, "query", q)
	if e := one("invalid query"); e.Outcome != audit.Failure {
		t.Errorf("invalid query: outcome %q", e.Outcome)
	}

	call(t, cs, "create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "secret plan"})
	e = one("create_annotation")
	if args, _ := e.Details["args"].(map[string]any); args["note"] != "[redacted]" || args["day"] != "2026-03-02" || e.Outcome != audit.Success {
		t.Errorf("create_annotation entry = %+v", e)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].Action != "annotation.created" || ev[0].RequestID != e.RequestID {
		t.Errorf("annotation.created shares the request id: %+v", ev)
	}
}

// agentVerifier is policyVerifier whose tokens "agent:<token>" belong to an agent (authz.Principal.AgentAccount, as
// iam.VerifyToken sets it).
type agentVerifier struct{ policyVerifier }

func (v agentVerifier) VerifyToken(ctx context.Context, tok string) (authz.Principal, error) {
	plain, agent := strings.CutPrefix(tok, "agent:")
	p, err := v.policyVerifier.VerifyToken(ctx, plain)
	if agent && err == nil {
		p.AgentAccount = &authz.AgentAccount{Group: "paperclip"}
	}
	return p, err
}

// costEngine reads 7 rows and 700 bytes per query, as ClickHouse's progress reports them to the call's Cost.
type costEngine struct{ fakeEngine }

func (e *costEngine) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	if c := semantic.CostOf(ctx); c != nil {
		c.Add(7, 700)
	}
	return e.fakeEngine.Run(ctx, s, q)
}

// TestToolCalledAgentAndCost: an agent's calls name the agent and its group (concept §6.8), and every entry carries
// what the call's queries read; other credentials get no agent fields.
func TestToolCalledAgentAndCost(t *testing.T) {
	sink := &auditSink{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &costEngine{},
		Auth: auth.New(agentVerifier{}, nil), Audit: &audit.Writer{Store: sink}}))
	t.Cleanup(srv.Close)
	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	for _, c := range []struct {
		tok, group string
		agent      bool
	}{{"agent:sat-write", "paperclip", true}, {"pat-write", "", false}} {
		call(t, connect(t, srv.URL, c.tok), "query", q)
		ev := sink.calls()
		if len(ev) != 1 {
			t.Fatalf("%s: %d entries", c.tok, len(ev))
		}
		d := ev[0].Details
		if d["read_rows"] != uint64(7) || d["read_bytes"] != uint64(700) {
			t.Errorf("%s: cost %v rows, %v bytes, want 7 and 700", c.tok, d["read_rows"], d["read_bytes"])
		}
		if _, ok := d["agent_id"]; ok != c.agent || (c.agent && (d["agent_id"] != int64(5) || d["agent_group"] != c.group)) {
			t.Errorf("%s: agent fields %v %v", c.tok, d["agent_id"], d["agent_group"])
		}
	}
	call(t, connect(t, srv.URL, "sat-write"), "list_sites", map[string]any{})
	if ev := sink.calls(); len(ev) != 1 || ev[0].Details["agent_id"] != nil || ev[0].Details["read_rows"] != uint64(0) {
		t.Errorf("integration service account: %+v", ev)
	}
}

// TestToolCalledRequestID: a proxy's X-Request-Id is kept (and echoed), other values are replaced.
func TestToolCalledRequestID(t *testing.T) {
	sink := &auditSink{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{},
		Auth: testAuth, Audit: &audit.Writer{Store: sink}}))
	t.Cleanup(srv.Close)
	for id, keep := range map[string]bool{"req-42.a_b": true, "bad id;drop": false, strings.Repeat("x", 65): false, "": false} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sites","arguments":{}}}`))
		req.Header.Set("Authorization", "Bearer org1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header["X-Request-Id"] = []string{id}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		ev := sink.calls()
		got := resp.Header.Get("X-Request-Id")
		if len(ev) != 1 || ev[0].RequestID != got || (got == id) != keep || got == "" {
			t.Errorf("X-Request-Id %q: response %q, entries %+v", id, got, ev)
		}
	}
}

// TestOAuthStepUpAudited: a call scopeGate refuses is logged as denied.
func TestOAuthStepUpAudited(t *testing.T) {
	sink := &auditSink{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{},
		Auth: auth.New(oauthVerifier{}, nil), OAuth: challenger{}, Audit: &audit.Writer{Store: sink}}))
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query","arguments":{"site_ids":[1]}}}`))
	req.Header.Set("Authorization", "Bearer sites-only")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if ev := sink.calls(); resp.StatusCode != http.StatusForbidden || len(ev) != 1 || ev[0].Outcome != audit.Denied ||
		ev[0].TargetID != "query" || ev[0].SiteID != 1 || ev[0].CredentialType != string(authz.CredOAuth) {
		t.Errorf("refused call: %d %+v", resp.StatusCode, ev)
	}
}

// TestStdioToolCalled: stdio calls are audited with a fresh request id each.
func TestStdioToolCalled(t *testing.T) {
	sink := &auditSink{}
	o := Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{}, Auth: testAuth, Audit: &audit.Writer{Store: sink}}
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = ServeStdio(t.Context(), o, "org1", st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	call(t, cs, "list_sites", map[string]any{})
	call(t, cs, "list_sites", map[string]any{})
	if ev := sink.calls(); len(ev) != 2 || ev[0].RequestID == "" || ev[0].RequestID == ev[1].RequestID || ev[0].Details["rows"] != 1 {
		t.Errorf("stdio entries = %+v", ev)
	}
}

func TestRowCount(t *testing.T) {
	for _, c := range []struct {
		v    any
		want int
	}{
		{semantic.Result{Columns: make([]semantic.Column, 3), Rows: [][]any{{1}}}, 1},
		{SitesOutput{Sites: make([]api.Site, 2)}, 2},
		{sites.Annotation{}, 1},
		{[]int{1, 2, 3}, 3},
		{(*semantic.Result)(nil), 0},
	} {
		if got := rowCount(c.v); got != c.want {
			t.Errorf("rowCount(%T) = %d, want %d", c.v, got, c.want)
		}
	}
}
