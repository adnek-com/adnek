package mcpserver

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
)

// restrictedTokens are the credentials of restrictedVerifier: an admin token with every read and write scope, in an
// org whose MCP ceiling allows visitor data and writes, so only the restrictions (and the org's deny classes) narrow it.
var restrictedTokens = map[string]struct {
	deny []string // org mcp_deny_classes
	r    authz.Restrictions
}{
	"plain":         {},
	"org-commerce":  {deny: []string{"commerce"}},
	"cred-error":    {r: authz.Restrictions{DenyClasses: []string{"error_text"}}},
	"insights-only": {r: authz.Restrictions{Toolsets: []string{"insights"}}},
	"month":         {r: authz.Restrictions{MaxRangeDays: 31}},
	"three-days":    {r: authz.Restrictions{MaxRangeDays: 3}},
	"read":          {r: authz.Restrictions{WriteMode: authz.WriteRead}},
	"limited":       {r: authz.Restrictions{Limits: authz.Limits{PerMin: 2}}},
	"one-write":     {r: authz.Restrictions{Limits: authz.Limits{WritesPerHour: 1}}},
	"bytes":         {r: authz.Restrictions{Limits: authz.Limits{ReadBytesPerDay: 1500}}},
	"tracking-only": {r: authz.Restrictions{Toolsets: []string{"tracking"}}},
	"state-access": {deny: []string{"commerce"}, r: authz.Restrictions{Toolsets: []string{"state"}, DenyClasses: []string{"error_text"},
		WriteMode: authz.WriteRead, MaxRangeDays: 31, Limits: authz.Limits{PerDay: 100}}},
}

type restrictedVerifier struct{}

func (restrictedVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	c, ok := restrictedTokens[tok]
	if !ok {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	id := int64(100 + slices.Index(slices.Sorted(func(yield func(string) bool) {
		for k := range restrictedTokens {
			if !yield(k) {
				return
			}
		}
	}), tok)) // one limit budget per token
	return authz.Principal{OrgID: 1, Kind: authz.KindServiceAccount, ServiceAccountID: 5,
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin, VisitorData: true}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPDenyClasses: c.deny,
			MCPScopeCeiling: []authz.Permission{authz.StatsRead, authz.VisitsRead, authz.ConfigWrite}}},
		Cred: authz.Credential{Type: authz.CredServiceToken, ID: id, Restrictions: c.r,
			Scopes: []authz.Permission{authz.StatsRead, authz.VisitsRead, authz.AnnotationsWrite}},
	}, nil
}

func (restrictedVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// scopeEngine records the scope of every query.
type scopeEngine struct {
	mu     sync.Mutex
	scopes []semantic.Scope
}

func (e *scopeEngine) Run(ctx context.Context, s semantic.Scope, _ semantic.Query) (*semantic.Result, error) {
	if c := semantic.CostOf(ctx); c != nil {
		c.Add(1, 1000) // what ClickHouse would report
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scopes = append(e.scopes, s)
	return &semantic.Result{Columns: []semantic.Column{{ID: "visitors", Kind: "metric", Type: "number"}}, Rows: [][]any{{1}}}, nil
}

func (e *scopeEngine) last() (semantic.Scope, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.scopes) == 0 {
		return semantic.Scope{}, 0
	}
	return e.scopes[len(e.scopes)-1], len(e.scopes)
}

func restrictedServer(t *testing.T, readonly bool) (string, *scopeEngine, *auditSink) {
	t.Helper()
	eng, sink := &scopeEngine{}, &auditSink{}
	o := policyOptions(&fakeExplore{}, sink)
	o.Engine, o.Auth, o.Audit = eng, auth.New(restrictedVerifier{}, nil), &audit.Writer{Store: sink}
	o.Orders = func(context.Context, uint32, uint32, semantic.OrdersQuery) ([]semantic.Order, error) { return nil, nil }
	o.ErrorGroups = func(context.Context, uint32, uint32, semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		return nil, nil
	}
	srv := httptest.NewServer(handler(o, readonly))
	t.Cleanup(srv.Close)
	return srv.URL, eng, sink
}

var (
	monthQuery = map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-31", "metrics": []string{"visitors"}}
	orders     = map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"}
	errGroups  = map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-31"}
	note       = map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy"}
)

func refused(t *testing.T, cs *mcp.ClientSession, tool string, args any, want string) {
	t.Helper()
	if res, text := call(t, cs, tool, args); !res.IsError || !strings.Contains(text, want) {
		t.Errorf("%s: error %v %q, want a refusal containing %q", tool, res.IsError, text, want)
	}
}

func allowed(t *testing.T, cs *mcp.ClientSession, tool string, args any) {
	t.Helper()
	if res, text := call(t, cs, tool, args); res.IsError {
		t.Errorf("%s: %s", tool, text)
	}
}

// TestRestrictionsDenyClasses: a class denied by the org or by the credential hides the tools of that class and
// reaches the semantic layer for query (metrics and dimensions of the class); get_catalog leaves them out.
func TestRestrictionsDenyClasses(t *testing.T) {
	url, eng, sink := restrictedServer(t, false)
	cs := connect(t, url, "plain")
	if !listed(t, cs, "list_orders") || !listed(t, cs, "list_error_groups") {
		t.Fatal("unrestricted: commerce and error tools must be listed")
	}
	allowed(t, cs, "list_orders", orders)

	cs = connect(t, url, "org-commerce")
	if listed(t, cs, "list_orders") || !listed(t, cs, "list_error_groups") {
		t.Error("org denies commerce: list_orders listed, or error tools hidden")
	}
	refused(t, cs, "list_orders", orders, "commerce data")
	allowed(t, cs, "query", monthQuery)
	if s, _ := eng.last(); !slices.Equal(s.DeniedClasses, []string{"commerce"}) {
		t.Errorf("query scope denied classes = %v, want [commerce]", s.DeniedClasses)
	}
	_, text := call(t, cs, "get_catalog", struct{}{})
	if strings.Contains(text, `"revenue"`) || strings.Contains(text, `"product_sku"`) || !strings.Contains(text, `"visitors"`) {
		t.Error("get_catalog lists commerce fields while the org denies them")
	}

	cs = connect(t, url, "cred-error")
	if listed(t, cs, "list_error_groups") || listed(t, cs, "set_error_group_state") || !listed(t, cs, "list_orders") {
		t.Error("credential denies error_text: tool list wrong")
	}
	refused(t, cs, "list_error_groups", errGroups, "error_text data")
	allowed(t, cs, "query", monthQuery)
	if s, _ := eng.last(); !slices.Equal(s.DeniedClasses, []string{"error_text"}) {
		t.Errorf("query scope denied classes = %v, want [error_text]", s.DeniedClasses)
	}
	if !slices.ContainsFunc(sink.calls(), func(e audit.Event) bool {
		return e.Action == ToolCalledAction && e.TargetID == "list_error_groups" && e.Outcome == audit.Denied
	}) {
		t.Error("the refused call is not audited as denied")
	}
}

// TestRestrictionsToolsets: only the tools of the credential's toolsets are listed and callable.
func TestRestrictionsToolsets(t *testing.T) {
	url, _, _ := restrictedServer(t, false)
	cs := connect(t, url, "insights-only")
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Tools) == 0 {
		t.Fatal("no tools listed")
	}
	for _, tool := range tl.Tools {
		if specs[tool.Name].Toolset != ToolsetInsights && tool.Name != "get_access" { // get_access is in every toolset
			t.Errorf("%s (toolset %s) listed", tool.Name, specs[tool.Name].Toolset)
		}
	}
	refused(t, cs, "query", monthQuery, "toolset reporting")
	refused(t, cs, "list_sites", struct{}{}, "toolset state")
	if !listed(t, cs, "get_access") {
		t.Error("get_access is not offered outside the state toolset")
	}
	allowed(t, cs, "get_access", struct{}{})
}

// TestRestrictionsMaxRange: a period over max_range_days is refused before any query, for query and for the other
// tools with a period; the scope carries the limit for the semantic layer.
func TestRestrictionsMaxRange(t *testing.T) {
	url, eng, _ := restrictedServer(t, false)
	cs := connect(t, url, "month")
	allowed(t, cs, "query", monthQuery)
	s, n := eng.last()
	if s.MaxRangeDays != 31 {
		t.Errorf("scope MaxRangeDays = %d, want 31", s.MaxRangeDays)
	}
	long := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-04-01", "metrics": []string{"visitors"}}
	refused(t, cs, "query", long, "at most 31 days")
	cmp := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-31", "metrics": []string{"visitors"},
		"compare_from": "2025-01-01", "compare_to": "2025-12-31"}
	refused(t, cs, "query", cmp, "at most 31 days")
	refused(t, cs, "list_orders", map[string]any{"site_id": 1, "from": "2026-01-01", "to": "2026-03-31"}, "at most 31 days")
	if _, after := eng.last(); after != n {
		t.Error("a refused period reached the engine")
	}
}

// TestRestrictionsLimits: per_min and writes_per_hour budgets of a credential.
func TestRestrictionsLimits(t *testing.T) {
	limits = &callLimits{byID: map[string]*iam.Limiter{}} // fresh budgets for -count > 1
	url, _, _ := restrictedServer(t, false)
	cs := connect(t, url, "limited")
	var a AccessOutput // get_access reports the limit and its use, its own call included
	if result(t, cs, "get_access", map[string]any{}, &a); !slices.Equal(a.Limits.Calls, []CallUsage{{"per_min", 2, 1}}) {
		t.Errorf("get_access limits = %+v", a.Limits)
	}
	allowed(t, cs, "list_sites", struct{}{})
	refused(t, cs, "list_sites", struct{}{}, "limit of 2 calls per minute")
	if res, _ := call(t, connect(t, url, "plain"), "list_sites", struct{}{}); res.IsError {
		t.Error("another credential shares the budget")
	}

	cs = connect(t, url, "one-write")
	allowed(t, cs, "create_annotation", note)
	allowed(t, cs, "list_sites", struct{}{}) // reads do not count against writes_per_hour
	if result(t, cs, "get_access", map[string]any{}, &a); !slices.Equal(a.Limits.Calls, []CallUsage{{"writes_per_hour", 1, 1}}) {
		t.Errorf("get_access limits = %+v", a.Limits)
	}
	refused(t, cs, "create_annotation", note, "limit of 1 changes per hour")
}

// TestReadOnly: /mcp/readonly lists and runs only read tools (readOnlyHint), for a credential that may write; on /mcp
// write_mode read does the same.
func TestReadOnly(t *testing.T) {
	ro, _, _ := restrictedServer(t, true)
	full, _, _ := restrictedServer(t, false)
	if !listed(t, connect(t, full, "plain"), "create_annotation") {
		t.Fatal("/mcp: create_annotation must be listed for a writing credential")
	}
	for name, cs := range map[string]*mcp.ClientSession{"/mcp/readonly": connect(t, ro, "plain"), "write_mode read": connect(t, full, "read")} {
		tl, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(tl.Tools) < 10 {
			t.Fatalf("%s: only %d tools listed", name, len(tl.Tools))
		}
		for _, tool := range tl.Tools {
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Errorf("%s: %s listed without readOnlyHint", name, tool.Name)
			}
		}
		refused(t, cs, "create_annotation", note, "read-only")
		allowed(t, cs, "query", monthQuery)
		if _, text := call(t, cs, "get_access", struct{}{}); strings.Contains(text, `"create_annotation"`) || !strings.Contains(text, `"query"`) {
			t.Errorf("%s: get_access = %s, want the read tools only", name, text)
		}
	}
}

// TestToolsetsKnown: every registry toolset can be chosen in a credential's restrictions, and the registry classes are
// the semantic layer's.
func TestToolsetsKnown(t *testing.T) {
	for _, s := range registry {
		if !slices.Contains(authz.MCPToolsets, string(s.Toolset)) {
			t.Errorf("%s: toolset %q is not in authz.MCPToolsets", s.Name, s.Toolset)
		}
		if s.Class != ClassAggregate && !slices.Contains(authz.MCPDenyClasses, string(s.Class)) {
			t.Errorf("%s: class %q cannot be denied (authz.MCPDenyClasses)", s.Name, s.Class)
		}
	}
}

// TestRestrictionsStateTools: the state, digest and install tools follow the toolsets like every other tool, and
// get_access shows the org's denied classes and the credential's restrictions, listing only the tools they leave.
func TestRestrictionsStateTools(t *testing.T) {
	url, _, _ := restrictedServer(t, false)
	state := []string{"get_org_state", "get_site_state"}
	tracking := []string{"verify_install", "get_access"} // get_tracking_setup needs Options.State: same toolset; get_access: every toolset
	cs := connect(t, url, "plain")
	for _, tool := range append(append(slices.Clone(state), tracking...), "get_digest", "get_access") {
		if !listed(t, cs, tool) {
			t.Errorf("unrestricted: %s not listed", tool)
		}
	}
	cs = connect(t, url, "tracking-only")
	for _, tool := range tracking {
		if !listed(t, cs, tool) {
			t.Errorf("tracking toolset: %s not listed", tool)
		}
	}
	for _, tool := range append(slices.Clone(state), "get_digest") {
		if listed(t, cs, tool) {
			t.Errorf("tracking toolset: %s listed", tool)
		}
	}
	refused(t, cs, "get_org_state", struct{}{}, "toolset state")
	refused(t, cs, "get_digest", map[string]any{"site_id": 1}, "toolset insights")

	cs = connect(t, url, "state-access")
	_, text := call(t, cs, "get_access", struct{}{})
	for _, want := range []string{`"mcp_deny_classes":["commerce"]`, `"toolsets":["state"]`, `"deny_classes":["error_text"]`,
		`"write_mode":"read"`, `"max_range_days":31`, `"per_day":100`, `"get_org_state"`} {
		if !strings.Contains(text, want) {
			t.Errorf("get_access lacks %s: %s", want, text)
		}
	}
	for _, not := range []string{`"query"`, `"get_digest"`, `"verify_install"`} {
		if strings.Contains(text, not) {
			t.Errorf("get_access lists %s outside the toolsets: %s", not, text)
		}
	}
}

// classVisits is a visits log whose visits carry orders, goal revenue, an order and an exception.
type classVisits struct{ fakeVisits }

func classVisit() semantic.Visit {
	rev := 30.0
	return semantic.Visit{ID: "v1", Orders: 1, OrderRevenue: 99.5, GoalRevenue: &rev}
}

func (classVisits) Visits(context.Context, uint32, uint32, semantic.VisitsQuery) (*semantic.VisitList, error) {
	return &semantic.VisitList{Visits: []semantic.Visit{classVisit()}}, nil
}

func (classVisits) Visit(context.Context, uint32, uint32, string) (*semantic.VisitDetail, uint64, error) {
	return &semantic.VisitDetail{Visit: classVisit(), ActionList: []semantic.VisitAction{{Type: "pageview", Path: "/cart"},
		{Type: "order", Name: "order-4711", Revenue: 99.5}, {Type: "exception", Name: "TypeError: card 4111 declined"}}}, 42, nil
}

func (classVisits) Visitor(context.Context, uint32, uint32, string) (*semantic.VisitorProfile, uint64, error) {
	rev := 30.0
	return &semantic.VisitorProfile{VisitorID: "p1", ProfileSummary: semantic.ProfileSummary{VisitCount: 1, Orders: 1, OrderRevenue: 99.5,
		GoalRevenue: &rev, Visits: []semantic.Visit{classVisit()}}}, 42, nil
}

// TestRestrictionsClassLeaks: the tools of other classes leave out what a denied class covers (H2, H3): attribution
// refuses orders and drops goal revenue without commerce, the visit tools drop orders, revenue and ecommerce actions
// without commerce and exceptions without error_text, and their filters are held to the classes.
func TestRestrictionsClassLeaks(t *testing.T) {
	eng, sink := &scopeEngine{}, &auditSink{}
	o := policyOptions(&fakeExplore{}, sink)
	o.Engine, o.Auth, o.Audit, o.Visits = eng, auth.New(restrictedVerifier{}, nil), &audit.Writer{Store: sink}, classVisits{}
	o.Attribution = func(context.Context, uint32, []uint32, semantic.AttributionQuery) (*semantic.Attribution, error) {
		return &semantic.Attribution{Conversions: 2, Revenue: 80, HasRevenue: true,
			Rows: []semantic.AttributionRow{{Value: "search\u202e", Conversions: 2, Revenue: 80}}}, nil
	}
	srv := httptest.NewServer(handler(o, false))
	t.Cleanup(srv.Close)
	attr := map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-07", "conversion": "goal:3"}

	cs := connect(t, srv.URL, "plain")
	var a semantic.Attribution
	if result(t, cs, "get_attribution", attr, &a); a.Revenue != 80 || a.Rows[0].Revenue != 80 || a.Rows[0].Value != "search" {
		t.Errorf("unrestricted attribution = %+v (revenue kept, value cleaned by bind)", a)
	}
	if e := sink.calls(); len(e) == 0 || fmt.Sprint(e[len(e)-1].Details["classes"]) != "[aggregate commerce]" {
		t.Errorf("attribution with revenue: audited classes %v", e)
	}
	var d semantic.VisitDetail
	if result(t, cs, "get_visit", map[string]any{"site_id": 1, "visit_id": "v1"}, &d); len(d.ActionList) != 3 || d.OrderRevenue != 99.5 {
		t.Errorf("unrestricted visit = %+v", d)
	}

	cs = connect(t, srv.URL, "org-commerce")
	refused(t, cs, "get_attribution", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-07", "conversion": "orders"}, "commerce")
	a = semantic.Attribution{}
	if text := result(t, cs, "get_attribution", attr, &a); a.Revenue != 0 || a.HasRevenue || a.Rows[0].Revenue != 0 ||
		a.Rows[0].Conversions != 2 || strings.Contains(text, "80") {
		t.Errorf("attribution without commerce = %+v", a)
	}
	var l semantic.VisitList
	if text := result(t, cs, "list_visits", map[string]any{"site_id": 1}, &l); l.Visits[0].Orders != 0 || l.Visits[0].GoalRevenue != nil ||
		strings.Contains(text, "99.5") {
		t.Errorf("visits without commerce: %s", text)
	}
	d = semantic.VisitDetail{}
	if text := result(t, cs, "get_visit", map[string]any{"site_id": 1, "visit_id": "v1"}, &d); len(d.ActionList) != 2 ||
		strings.Contains(text, "order-4711") || strings.Contains(text, "99.5") || !strings.Contains(text, "TypeError") {
		t.Errorf("visit without commerce: %s", text)
	}
	var p VisitorProfileOutput
	if text := result(t, cs, "get_visitor_profile", map[string]any{"site_id": 1, "visitor_id": "p1"}, &p); strings.Contains(text, "99.5") ||
		strings.Contains(text, "30") || p.Visitor.Orders != 0 {
		t.Errorf("profile without commerce: %s", text)
	}
	refused(t, cs, "list_visits", map[string]any{"site_id": 1, "filters": []map[string]any{{"dimension": "product_sku", "op": "eq", "values": []string{"x"}}}}, "commerce")
	refused(t, cs, "list_visits", map[string]any{"site_id": 1, "filters": []map[string]any{{"dimension": "event_name", "op": "eq", "values": []string{"subscription_started"}}}}, "subscription")

	cs = connect(t, srv.URL, "cred-error")
	d = semantic.VisitDetail{}
	if text := result(t, cs, "get_visit", map[string]any{"site_id": 1, "visit_id": "v1"}, &d); len(d.ActionList) != 2 ||
		strings.Contains(text, "TypeError") || !strings.Contains(text, "order-4711") {
		t.Errorf("visit without error_text: %s", text)
	}
	refused(t, cs, "list_visits", map[string]any{"site_id": 1, "filters": []map[string]any{{"dimension": "props.message", "op": "contains", "values": []string{"card"}}}}, "error_text")
}

// TestCallLimitsAtomic (M4): concurrent calls never pass a budget together, a call refused by one budget does not use
// up another, and a lowered limit keeps the calls already counted.
func TestCallLimitsAtomic(t *testing.T) {
	c := &callLimits{byID: map[string]*iam.Limiter{}}
	p := authz.Principal{Cred: authz.Credential{Type: authz.CredServiceToken, ID: 9,
		Restrictions: authz.Restrictions{Limits: authz.Limits{PerMin: 5, PerDay: 100}}}}
	now := time.Now()
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if c.take(p, 0, now) == nil {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 5 {
		t.Fatalf("%d of 40 concurrent calls passed a limit of 5 per minute", n)
	}
	if u := c.usage(p, now); !slices.Equal(u, []CallUsage{{"per_min", 5, 5}, {"per_day", 100, 5}}) {
		t.Errorf("usage = %+v: the refused calls used up per_day", u)
	}
	p.Cred.Restrictions.Limits.PerMin = 3 // lowered: the calls counted so far still count
	if err := c.take(p, 0, now); err == nil {
		t.Error("a lowered limit reset the count")
	}
}

// TestGetAccessDecides (L10): get_access decides org:read at call time, whatever tools/list showed.
func TestGetAccessDecides(t *testing.T) {
	p := authz.Principal{OrgID: 1, Kind: authz.KindUser, UserID: 3, Via: authz.ViaMCP,
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true}}} // no membership
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{TokenInfo: &mcpauth.TokenInfo{Extra: map[string]any{principalKey: p}}}}
	if _, _, err := (tools{o: Options{Sites: fakeSites{}}}).getAccess(t.Context(), req, struct{}{}); err == nil {
		t.Error("get_access answered a principal without org:read")
	}
}

// TestRestrictionsReadBudget: read_bytes_per_day counts what a call's queries read after the call; the call that uses
// the budget up runs, later ones are refused, and get_access, still allowed, reports the bytes.
func TestRestrictionsReadBudget(t *testing.T) {
	readBytes = iam.NewBudget("test_read_bytes", 24*time.Hour) // a fresh budget for -count > 1
	url, _, _ := restrictedServer(t, false)
	cs := connect(t, url, "bytes")
	q := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-31", "metrics": []string{"visitors"}}
	allowed(t, cs, "query", q) // 1000 of 1500
	var a AccessOutput
	if result(t, cs, "get_access", map[string]any{}, &a); !slices.Equal(a.Limits.Calls, []CallUsage{{"read_bytes_per_day", 1500, 1000}}) {
		t.Errorf("get_access limits = %+v", a.Limits)
	}
	allowed(t, cs, "query", q) // 2000: over the budget, but it started within it
	refused(t, cs, "query", q, "budget of 1500 bytes read per day is used up (2000 bytes read)")
	refused(t, cs, "list_sites", struct{}{}, "read per day is used up")
	if result(t, cs, "get_access", map[string]any{}, &a); !slices.Equal(a.Limits.Calls, []CallUsage{{"read_bytes_per_day", 1500, 2000}}) {
		t.Errorf("get_access limits after the budget = %+v", a.Limits)
	}
	if res, _ := call(t, connect(t, url, "plain"), "query", q); res.IsError {
		t.Error("another credential shares the budget")
	}
}
