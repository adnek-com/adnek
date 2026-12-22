package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
)

var embedTestKey = []byte("embed test key, 32 bytes long!!!")

// embedEngine records the scope and query of every Run and answers any metric with 1 per row (a date column first
// with an interval).
type embedEngine struct {
	mu   sync.Mutex
	runs []semantic.Scope
	qs   []semantic.Query
	boom bool // Run panics
}

func (e *embedEngine) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	if e.boom {
		panic("boom")
	}
	if c := semantic.CostOf(ctx); c != nil {
		c.Add(1, 1000) // what ClickHouse would report
	}
	e.mu.Lock()
	e.runs, e.qs = append(e.runs, s), append(e.qs, q)
	e.mu.Unlock()
	res := &semantic.Result{Totals: map[string]any{}}
	row := []any{}
	if q.Interval != "" {
		res.Columns = append(res.Columns, semantic.Column{ID: "date", Kind: "dimension", Type: "date"})
		row = append(row, q.From)
	}
	for _, m := range q.Metrics {
		res.Columns = append(res.Columns, semantic.Column{ID: m, Kind: "metric", Type: "number"})
		row, res.Totals[m] = append(row, 1), 1
	}
	res.Rows = [][]any{row}
	if q.CompareFrom != "" { // what Engine.Run does: the same query over the comparison period, same scope
		e.mu.Lock()
		cq := q
		cq.From, cq.To, cq.CompareFrom, cq.CompareTo = q.CompareFrom, q.CompareTo, "", ""
		e.runs, e.qs = append(e.runs, s), append(e.qs, cq)
		e.mu.Unlock()
		res.Comparison = &semantic.Comparison{From: q.CompareFrom, To: q.CompareTo, Rows: [][]any{row}, Totals: res.Totals}
	}
	return res, nil
}

func (e *embedEngine) take() ([]semantic.Scope, []semantic.Query) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, q := e.runs, e.qs
	e.runs, e.qs = nil, nil
	return s, q
}

type fakeProfiles map[int64]iam.EmbedProfile

func (f fakeProfiles) EmbedProfile(_ context.Context, org uint32, id int64) (iam.EmbedProfile, error) {
	p, ok := f[id]
	if !ok || p.OrgID != org {
		return p, iam.ErrNotFound
	}
	return p, nil
}

// fakeMinters resolves the minting service tokens: 10 (org 1, admin, embed:mint), 11 (org 1, stats:read only), 12 (as
// 10 with read_bytes_per_day 1500 and one call per minute), 20 (org 2, admin, embed:mint); revoked ones are
// unauthenticated.
type fakeMinters struct{ revoked map[int64]bool }

func (f fakeMinters) TokenPrincipal(_ context.Context, org uint32, id int64) (authz.Principal, error) {
	scopes := map[int64][]authz.Permission{10: {authz.EmbedMint}, 11: {authz.StatsRead}, 12: {authz.EmbedMint}, 20: {authz.EmbedMint}}[id]
	if scopes == nil || f.revoked[id] || (id == 20) != (org == 2) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	pol := map[uint32]authz.OrgPolicy{1: testPolicies[1], 2: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}}}
	var r authz.Restrictions
	if id == 12 {
		r.Limits = authz.Limits{ReadBytesPerDay: 1500, PerMin: 1}
	}
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: org,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: id, Scopes: scopes, Restrictions: r},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{org: {Role: authz.RoleAdmin}}}, Policies: pol}, nil
}

type embedEnv struct {
	url      string
	eng      *embedEngine
	profiles fakeProfiles
	minters  fakeMinters
	sink     *auditSink
}

func embedSetup(t *testing.T) *embedEnv {
	t.Helper()
	env := &embedEnv{eng: &embedEngine{}, sink: &auditSink{}, minters: fakeMinters{revoked: map[int64]bool{}},
		profiles: fakeProfiles{
			1: {ID: 1, OrgID: 1, Name: "Customers", SiteIDs: []uint32{1, 3}, FilterDimension: "props.srv_customer_id",
				Tools: iam.EmbedTools, Classes: []string{"aggregate"}, TTLMinutes: 15, QuotaPerMin: 20, Enabled: true},
			2: {ID: 2, OrgID: 2, Name: "Org 2", SiteIDs: []uint32{2}, FilterDimension: "visit_props.srv_tenant",
				Tools: iam.EmbedTools, Classes: []string{"aggregate"}, TTLMinutes: 15, QuotaPerMin: 20, Enabled: true},
		}}
	ids, err := audit.NewIDHasher([]byte("audit key"))
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}, {ID: 3, OrgID: 1, Timezone: "UTC"}, {ID: 4, OrgID: 1}},
		2: {{ID: 2, OrgID: 2, Timezone: "UTC"}}}, Engine: env.eng, Auth: testAuth, Audit: &audit.Writer{Store: env.sink}, AuditIDs: ids,
		Embed: &iam.EmbedAuth{Key: embedTestKey, Profiles: env.profiles, Tokens: env.minters}}
	srv := httptest.NewServer(EmbedHandler(o))
	t.Cleanup(srv.Close)
	env.url = srv.URL
	return env
}

// mint returns an embed token of profile id for subject, minted by service token act.
func (env *embedEnv) mint(t *testing.T, id, act int64, subject string) string {
	t.Helper()
	tok, _, err := iam.MintEmbed(embedTestKey, env.profiles[id], act, subject, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// status posts tools/list with tok and returns the HTTP status.
func status(t *testing.T, url, tok string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// embedArgs are valid arguments of every embed tool, without sites (they come from the token).
var embedArgs = map[string]map[string]any{
	"query":          {"from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}, "compare_from": "2026-02-22", "compare_to": "2026-02-28"},
	"get_timeseries": {"site_id": 1, "from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}},
	"get_anomalies":  {"site_id": 3, "from": "2026-03-01", "to": "2026-03-07"},
	"render_chart":   {"from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}, "interval": "day", "type": "line", "format": "svg"},
}

// TestEmbedToolsRunThroughEngine: the EmbedOK tools are exactly iam.EmbedTools, and every one of them runs all its
// queries through Engine.Run with the token's row filter, compare windows and anomaly baselines included. A tool that
// answered without Engine.Run, or ran a query without the filter, fails here.
func TestEmbedToolsRunThroughEngine(t *testing.T) {
	var ok []string
	for _, s := range registry {
		if s.EmbedOK {
			ok = append(ok, s.Name)
		}
	}
	if !slices.Equal(ok, iam.EmbedTools) {
		t.Fatalf("EmbedOK tools %v, iam.EmbedTools %v: keep them equal", ok, iam.EmbedTools)
	}
	env := embedSetup(t)
	cs := connect(t, env.url, env.mint(t, 1, 10, "c-42"))
	for _, name := range ok {
		args, found := embedArgs[name]
		if !found {
			t.Fatalf("%s: add its arguments to embedArgs", name)
		}
		res, text := call(t, cs, name, args)
		if res.IsError {
			t.Fatalf("%s: %s", name, text)
		}
		scopes, qs := env.eng.take()
		if len(scopes) == 0 {
			t.Fatalf("%s answered without Engine.Run", name)
		}
		for i, s := range scopes {
			if s.RowFilter == nil || *s.RowFilter != (semantic.RowFilter{Dimension: "props.srv_customer_id", Value: "c-42"}) {
				t.Errorf("%s: query %d (%s..%s) without the row filter: %+v", name, i, qs[i].From, qs[i].To, s.RowFilter)
			}
			if s.OrgID != 1 || len(s.SiteIDs) == 0 || s.VisitorLevel ||
				!slices.Contains(s.DeniedClasses, "visitor") || !slices.Contains(s.DeniedClasses, "commerce") {
				t.Errorf("%s: scope %+v", name, s)
			}
		}
		if name == "query" && len(scopes) != 2 {
			t.Errorf("query with compare_from: %d runs, want the period and its comparison", len(scopes))
		}
		if name == "get_anomalies" && qs[0].From >= "2026-03-01" {
			t.Errorf("get_anomalies queried from %s: no baseline weeks", qs[0].From)
		}
	}
}

// TestEmbedArgumentsCannotWiden: filters on the dimension, other sites, groups or visitor fields never lift the token's
// row filter or scope.
func TestEmbedArgumentsCannotWiden(t *testing.T) {
	env := embedSetup(t)
	cs := connect(t, env.url, env.mint(t, 1, 10, "c-42"))
	q := func(kv ...any) map[string]any {
		m := map[string]any{"from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	for name, args := range map[string]map[string]any{
		"other subject":   q("filters", []map[string]any{{"dimension": "props.srv_customer_id", "op": "eq", "values": []string{"c-7"}}}),
		"negated subject": q("filters", []map[string]any{{"dimension": "props.srv_customer_id", "op": "neq", "values": []string{"c-42"}}}),
		"in with others":  q("filters", []map[string]any{{"dimension": "props.srv_customer_id", "op": "in", "values": []string{"c-42", "c-7"}}}),
		"grouped by it":   q("dimensions", []string{"props.srv_customer_id"}),
	} {
		if res, text := call(t, cs, "query", args); res.IsError {
			t.Fatalf("%s: %s", name, text)
		}
		scopes, _ := env.eng.take()
		if len(scopes) != 1 || scopes[0].RowFilter == nil || scopes[0].RowFilter.Value != "c-42" {
			t.Errorf("%s: scopes %+v", name, scopes)
		}
	}
	for name, args := range map[string]map[string]any{
		"site outside the token":  q("site_ids", []uint32{4}),
		"site of another org":     q("site_ids", []uint32{2}),
		"visitor-level dimension": q("dimensions", []string{"visitor_id"}),
	} {
		res, text := call(t, cs, "query", args)
		scopes, _ := env.eng.take()
		if !res.IsError && (len(scopes) == 0 || scopes[0].VisitorLevel) {
			t.Errorf("%s: allowed: %s", name, text)
		}
		if res.IsError && name != "visitor-level dimension" && len(scopes) > 0 {
			t.Errorf("%s: ran %d queries", name, len(scopes))
		}
	}
	// Sites default to the token's; an insight tool with one of them works, one site_id is required with several.
	if res, text := call(t, cs, "get_timeseries", map[string]any{"from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}}); !res.IsError ||
		!strings.Contains(text, "site_id: one of [1 3]") {
		t.Errorf("get_timeseries without site_id on two sites: %s", text)
	}
	if res, text := call(t, cs, "get_timeseries", map[string]any{"site_id": 3, "from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"},
		"compare": "year"}); res.IsError {
		t.Errorf("get_timeseries on site 3: %s", text)
	}
	if scopes, _ := env.eng.take(); len(scopes) != 2 || scopes[1].RowFilter == nil || !slices.Equal(scopes[1].SiteIDs, []uint32{3}) {
		t.Errorf("get_timeseries compare year: %+v", scopes)
	}
	if res, _ := call(t, cs, "query", q()); res.IsError {
		t.Error("query without site_ids")
	}
	if _, qs := env.eng.take(); len(qs) != 1 || !slices.Equal(qs[0].SiteIDs, []uint32{1, 3}) {
		t.Errorf("query without site_ids ran %+v", qs)
	}
}

// TestEmbedIsolation: two subjects of one profile and a profile of another org each see only their own scope.
func TestEmbedIsolation(t *testing.T) {
	env := embedSetup(t)
	for _, c := range []struct {
		profile, act int64
		sub          string
		org          uint32
		site         uint32
		dim          string
	}{{1, 10, "a", 1, 1, "props.srv_customer_id"}, {1, 10, "b", 1, 1, "props.srv_customer_id"}, {2, 20, "a", 2, 2, "visit_props.srv_tenant"}} {
		cs := connect(t, env.url, env.mint(t, c.profile, c.act, c.sub))
		if res, text := call(t, cs, "query", map[string]any{"site_ids": []uint32{c.site}, "from": "2026-03-01", "to": "2026-03-07",
			"metrics": []string{"visits"}}); res.IsError {
			t.Fatalf("%+v: %s", c, text)
		}
		scopes, _ := env.eng.take()
		if len(scopes) != 1 || scopes[0].OrgID != c.org || *scopes[0].RowFilter != (semantic.RowFilter{Dimension: c.dim, Value: c.sub}) {
			t.Errorf("%+v: scopes %+v", c, scopes)
		}
		other := map[uint32]uint32{1: 2, 2: 1}[c.site]
		if res, _ := call(t, cs, "query", map[string]any{"site_ids": []uint32{other}, "from": "2026-03-01", "to": "2026-03-07",
			"metrics": []string{"visits"}}); !res.IsError {
			t.Errorf("%+v: read site %d of the other org", c, other)
		}
	}
}

// TestEmbedTokenValidation: only valid embed tokens of an enabled profile and a live minter are accepted, and embed
// tokens are refused on /mcp.
func TestEmbedTokenValidation(t *testing.T) {
	env := embedSetup(t)
	good := env.mint(t, 1, 10, "c-42")
	if got := status(t, env.url, good); got != http.StatusOK {
		t.Fatalf("valid token: %d", got)
	}
	c, err := iam.ParseEmbed(embedTestKey, good, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload, _, _ := strings.Cut(good, ".")
	expired, _, _ := iam.MintEmbed(embedTestKey, env.profiles[1], 10, "c-42", time.Now().Add(-time.Hour))
	otherKey, _, _ := iam.MintEmbed([]byte("another key"), env.profiles[1], 10, "c-42", time.Now())
	stats := env.mint(t, 1, 11, "c-42") // minted by a token without embed:mint
	for name, tok := range map[string]string{
		"/mcp token":          "org1",
		"tampered":            payload + "x." + strings.SplitN(good, ".", 2)[1],
		"no signature":        payload,
		"other key":           otherKey,
		"expired":             expired,
		"minter lacks scope":  stats,
		"minter of other org": env.mint(t, 2, 10, "c-42"),
	} {
		if got := status(t, env.url, tok); got != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, got)
		}
	}
	if c.Aud != iam.EmbedAudience || c.Sub != "c-42" || c.Act != 10 || c.Exp-c.Iat != 15*60 {
		t.Errorf("claims %+v", c)
	}
	// Embed tokens on /mcp (another audience): rejected like any unknown token.
	mcpSrv := httptest.NewServer(Handler(Options{Sites: fakeSites{}, Engine: env.eng, Auth: testAuth}))
	t.Cleanup(mcpSrv.Close)
	if got := status(t, mcpSrv.URL, good); got != http.StatusUnauthorized {
		t.Errorf("embed token on /mcp: %d, want 401", got)
	}
	// Disabling the profile, changing its dimension or revoking the minter stops the token at once.
	p := env.profiles[1]
	p.Enabled = false
	env.profiles[1] = p
	if got := status(t, env.url, good); got != http.StatusUnauthorized {
		t.Errorf("disabled profile: %d", got)
	}
	p.Enabled, p.FilterDimension = true, "props.srv_other"
	env.profiles[1] = p
	if got := status(t, env.url, good); got != http.StatusUnauthorized {
		t.Errorf("changed filter dimension: %d", got)
	}
	p.FilterDimension = "props.srv_customer_id"
	env.profiles[1] = p
	env.minters.revoked[10] = true
	if got := status(t, env.url, good); got != http.StatusUnauthorized {
		t.Errorf("revoked minter: %d", got)
	}
	env.minters.revoked[10] = false
	// MCP turned off for the org: 403, like /mcp.
	pol := testPolicies[1]
	testPolicies[1] = authz.OrgPolicy{MCPEnabled: false, MCPScopeCeiling: pol.MCPScopeCeiling}
	got := status(t, env.url, good)
	testPolicies[1] = pol
	if got != http.StatusForbidden {
		t.Errorf("MCP off: %d, want 403", got)
	}
}

// TestEmbedToolsQuotaAudit: the token lists and runs only its profile's tools, each subject has its own quota, and the
// audit entry names the profile and a keyed hash of the subject, never the subject.
func TestEmbedToolsQuotaAudit(t *testing.T) {
	env := embedSetup(t)
	p := env.profiles[1]
	p.Tools, p.QuotaPerMin = []string{"query", "get_timeseries"}, 2
	env.profiles[1] = p
	tok := env.mint(t, 1, 10, "quota-a")
	cs := connect(t, env.url, tok)
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tl.Tools {
		names = append(names, tool.Name)
	}
	if slices.Sort(names); !slices.Equal(names, []string{"get_timeseries", "query"}) {
		t.Errorf("tools/list = %v", names)
	}
	// A tool the profile dropped after minting is refused although the token names it.
	if res, text := call(t, cs, "get_anomalies", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "not available") {
		t.Errorf("get_anomalies: %s", text)
	}
	q := map[string]any{"site_ids": []uint32{1}, "from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}}
	for i := range 2 {
		if res, text := call(t, cs, "query", q); res.IsError {
			t.Fatalf("call %d: %s", i, text)
		}
	}
	if res, text := call(t, cs, "query", q); !res.IsError || !strings.Contains(text, "2 calls per minute") {
		t.Errorf("over the quota: %s", text)
	}
	if res, text := call(t, connect(t, env.url, env.mint(t, 1, 10, "quota-b")), "query", q); res.IsError {
		t.Errorf("another subject has its own quota: %s", text)
	}
	calls := env.sink.calls()
	outcomes := []string{audit.Denied, audit.Success, audit.Success, audit.Denied, audit.Success}
	if len(calls) != len(outcomes) {
		t.Fatalf("%d mcp.tool_called entries, want %d", len(calls), len(outcomes))
	}
	for i, e := range calls {
		raw, _ := json.Marshal(e.Details)
		if e.CredentialType != string(authz.CredEmbed) || e.CredentialID != 10 || e.Details["embed_profile_id"] != int64(1) ||
			strings.Contains(string(raw), "quota-") || len(e.Details["embed_subject"].(string)) != 64 || e.Outcome != outcomes[i] {
			t.Errorf("entry %d: %s %s %s", i, e.TargetID, e.Outcome, raw)
		}
	}
	if calls[0].Details["embed_subject"] != calls[3].Details["embed_subject"] || calls[0].Details["embed_subject"] == calls[4].Details["embed_subject"] {
		t.Error("the audit hash must be one per subject")
	}
}

// TestEmbedTrashedSites: a site of a multi-site profile in the trash drops out of its tokens (calls without site
// arguments keep working on the others); with every site in the trash the token is refused, saying why.
func TestEmbedTrashedSites(t *testing.T) {
	env := embedSetup(t)
	tok := env.mint(t, 1, 10, "c-42")
	p := env.profiles[1]
	p.Trashed = []uint32{1}
	env.profiles[1] = p
	cs := connect(t, env.url, tok)
	if res, text := call(t, cs, "query", embedArgs["query"]); res.IsError {
		t.Fatalf("query with one site in the trash: %s", text)
	}
	if scopes, qs := env.eng.take(); len(qs) == 0 || !slices.Equal(qs[0].SiteIDs, []uint32{3}) || !slices.Equal(scopes[0].SiteIDs, []uint32{3}) {
		t.Errorf("queried %v, want the site outside the trash", qs)
	}
	if res, text := call(t, cs, "get_anomalies", map[string]any{"from": "2026-03-01", "to": "2026-03-07"}); res.IsError {
		t.Errorf("get_anomalies without site_id, one site left: %s", text)
	}
	p.Trashed = []uint32{1, 3}
	env.profiles[1] = p
	req, _ := http.NewRequest(http.MethodPost, env.url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "trash") {
		t.Errorf("every site in the trash: %d %s", resp.StatusCode, body)
	}
}

// TestEmbedReadBudget: embed tokens draw from the minting token's read_bytes_per_day, all its sessions and subjects
// together, and are refused once it is used up; the minter's call limits stay its own.
func TestEmbedReadBudget(t *testing.T) {
	readBytes = iam.NewBudget("test_embed_read_bytes", 24*time.Hour) // a fresh budget for -count > 1
	env := embedSetup(t)
	q := map[string]any{"from": "2026-03-01", "to": "2026-03-07", "metrics": []string{"visits"}}
	a := connect(t, env.url, env.mint(t, 1, 12, "budget-a"))
	for i := range 2 { // 1000, then 2000 of 1500: the second started within the budget
		if res, text := call(t, a, "query", q); res.IsError {
			t.Fatalf("call %d: %s", i, text)
		}
	}
	b := connect(t, env.url, env.mint(t, 1, 12, "budget-b"))
	if res, text := call(t, b, "query", q); !res.IsError || !strings.Contains(text, "read per day is used up") {
		t.Errorf("another subject of the same minter over its budget: %s", text)
	}
	if res, text := call(t, connect(t, env.url, env.mint(t, 1, 10, "budget-a")), "query", q); res.IsError {
		t.Errorf("another minter shares the budget: %s", text)
	}
}
