package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// resourceTokens: service tokens of an org 1 admin with stats:read under an MCP ceiling of stats:read, changed per token.
var resourceTokens = map[string]func(p *authz.Principal){
	"admin":  func(*authz.Principal) {},
	"ingest": func(p *authz.Principal) { p.Cred.Scopes = []authz.Permission{authz.IngestWrite} },
	"ceiling": func(p *authz.Principal) {
		p.Policies[1] = authz.OrgPolicy{MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.MembersRead}}
	},
	"state-only":     func(p *authz.Principal) { p.Cred.Restrictions.Toolsets = []string{"state"} },
	"reporting-only": func(p *authz.Principal) { p.Cred.Restrictions.Toolsets = []string{"reporting"} },
	"no-aggregate": func(p *authz.Principal) {
		p.Policies[1] = authz.OrgPolicy{MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}, MCPDenyClasses: []string{"aggregate"}}
	},
	"three-days":  func(p *authz.Principal) { p.Cred.Restrictions.MaxRangeDays = 3 },
	"one-call":    func(p *authz.Principal) { p.Cred.ID, p.Cred.Restrictions.Limits.PerMin = 77, 1 },
	"bytes":       func(p *authz.Principal) { p.Cred.ID, p.Cred.Restrictions.Limits.ReadBytesPerDay = 78, 500 },
	"listen-once": func(p *authz.Principal) { p.Cred.ID, p.Cred.Restrictions.Limits.PerMin = 79, 1 },
}

type resourceVerifier struct{}

func (resourceVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	change, ok := resourceTokens[tok]
	if !ok {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	p := authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 1,
		Cred:     authz.Credential{Type: authz.CredServiceToken, ID: 30, Scopes: []authz.Permission{authz.StatsRead}},
		Grants:   authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}}}}
	change(&p)
	return p, nil
}

func (resourceVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func resourceOptions(sink *auditSink) Options {
	return Options{Sites: fakeSites{
		1: {{ID: 1, OrgID: 1, Name: "Site A", Domain: "a.example", Timezone: "UTC", Kind: sites.KindWebsite}},
		2: {{ID: 2, OrgID: 2, Name: "Site B", Domain: "b.example", Timezone: "UTC"}},
	}, Activity: fakeActivity{}, Engine: stateEngine{}, Auth: auth.New(resourceVerifier{}, nil), State: fakeState{},
		BaseURL: "https://adnek.example", Audit: &audit.Writer{Store: sink}}
}

// uris lists the resources and resource templates the session sees.
func uris(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	rl, err := cs.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := cs.ListResourceTemplates(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rl.CacheScope != "private" || tl.CacheScope != "private" {
		t.Errorf("list cache scopes %q %q, want private", rl.CacheScope, tl.CacheScope)
	}
	var out []string
	for _, r := range rl.Resources {
		if !strings.HasPrefix(r.URI, "skill://") { // listed for every caller over HTTP (TestSurfaceResources)
			out = append(out, r.URI)
		}
	}
	for _, r := range tl.ResourceTemplates {
		out = append(out, r.URITemplate)
	}
	slices.Sort(out)
	return out
}

func readResource(t *testing.T, url, tok, uri string) (*mcp.ReadResourceResult, error) {
	t.Helper()
	return connect(t, url, tok).ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri}) // a new session: no client cache
}

// TestResources: the state resources list and read per principal with the authorization of their tools, are private
// with a ttl, carry the tools' untrusted marking and write one mcp.tool_called entry per read.
func TestResources(t *testing.T) {
	sink := &auditSink{}
	srv := httptest.NewServer(Handler(resourceOptions(sink)))
	t.Cleanup(srv.Close)
	all := []string{"adnek://catalog", "adnek://org/state", "adnek://sites/{id}/state", chartAppURI} // the chart app with render_chart (uiapp.go)

	if got := uris(t, connect(t, srv.URL, "admin")); !slices.Equal(got, all) {
		t.Errorf("admin resources = %v", got)
	}
	reads := map[string]string{"adnek://org/state": "get_org_state", "adnek://sites/1/state": "get_site_state", "adnek://catalog": "get_catalog"}
	for uri, tool := range reads {
		res, err := readResource(t, srv.URL, "admin", uri)
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		if res.CacheScope != "private" || res.TTLMs <= 0 || len(res.Contents) != 1 || res.Contents[0].URI != uri {
			t.Errorf("%s: scope %q ttl %d contents %d", uri, res.CacheScope, res.TTLMs, len(res.Contents))
		}
		c := res.Contents[0]
		switch tool {
		case "get_site_state": // names written by members: the tool's marked block, cleaned
			if c.MIMEType != "text/plain" || !strings.HasPrefix(c.Text, UntrustedNotice) || !strings.Contains(c.Text, untrustedOpen) ||
				c.Meta["io.adnek/untrusted_columns"] == nil || !strings.Contains(c.Text, `"site_url":"https://adnek.example/sites/1"`) {
				t.Errorf("site state: %s %v %.300s", c.MIMEType, c.Meta, c.Text)
			}
		default:
			var v map[string]any
			if c.MIMEType != "application/json" || json.Unmarshal([]byte(c.Text), &v) != nil || len(v) == 0 {
				t.Errorf("%s: %s %.200s", uri, c.MIMEType, c.Text)
			}
		}
	}
	calls := sink.calls()
	if len(calls) != len(reads) {
		t.Fatalf("audit entries = %d, want %d", len(calls), len(reads))
	}
	for _, e := range calls {
		if e.TargetType != "mcp_resource" || e.Outcome != audit.Success || e.Details["resource"] != e.TargetID ||
			e.Details["tool"] != reads[e.TargetID] || e.CredentialType != string(authz.CredServiceToken) {
			t.Errorf("audit entry %+v", e)
		}
		if e.TargetID == "adnek://sites/1/state" && e.SiteID != 1 {
			t.Errorf("site state entry without its site: %+v", e)
		}
	}

	// Refusals: the mirrored tools' permission (role and scope), the MCP ceiling, toolsets and data classes; each read
	// refused is audited as denied.
	for _, c := range []struct {
		tok, uri, want string
		list           []string
	}{
		{"admin", "adnek://sites/2/state", "not found", all},         // another org's site reads like an unknown one
		{"ingest", "adnek://catalog", "lacks scope stats:read", all}, // listed: a token with the scope could read it
		{"ceiling", "adnek://catalog", "MCP policy", []string{"adnek://org/state"}},
		{"ceiling", "adnek://sites/1/state", "MCP policy", []string{"adnek://org/state"}},
		{"state-only", "adnek://catalog", "toolset", []string{"adnek://org/state", "adnek://sites/{id}/state"}},
		{"reporting-only", "adnek://org/state", "toolset", []string{"adnek://catalog", chartAppURI}},
		{"no-aggregate", "adnek://org/state", "reads aggregate data", nil},
	} {
		if got := uris(t, connect(t, srv.URL, c.tok)); !slices.Equal(got, c.list) {
			t.Errorf("%s: resources = %v, want %v", c.tok, got, c.list)
		}
		if _, err := readResource(t, srv.URL, c.tok, c.uri); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s reads %s: %v, want %q", c.tok, c.uri, err, c.want)
		}
		if e := sink.calls(); len(e) != 1 || e[0].Outcome != audit.Denied || e[0].TargetID != c.uri {
			t.Errorf("%s reads %s: audit %+v", c.tok, c.uri, e)
		}
	}
	if _, err := readResource(t, srv.URL, "admin", "adnek://sites/x/state"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("malformed site URI: %v", err)
	}
	// The tool itself checks stats:read too (it did not before the resource mirrored it).
	refused(t, connect(t, srv.URL, "ingest"), "get_catalog", map[string]any{}, "lacks scope stats:read")
	sink.calls()

	// max_range_days: the state's health windows are clamped as in the tool; call limits count reads.
	res, err := readResource(t, srv.URL, "three-days", "adnek://org/state")
	if err != nil || !strings.Contains(res.Contents[0].Text, `"counts_from"`) {
		t.Errorf("three days: %v", err)
	}
	if _, err := readResource(t, srv.URL, "one-call", "adnek://catalog"); err != nil {
		t.Fatal(err)
	}
	if _, err := readResource(t, srv.URL, "one-call", "adnek://catalog"); err == nil || !strings.Contains(err.Error(), "limit of 1 calls per minute") {
		t.Errorf("second read over a limit of one call per minute: %v", err)
	}
}

// costlyEngine reports 1000 bytes read per query to the call's Cost, as ClickHouse's progress would.
type costlyEngine struct{ stateEngine }

func (e costlyEngine) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	if c := semantic.CostOf(ctx); c != nil {
		c.Add(1, 1000)
	}
	return e.stateEngine.Run(ctx, s, q)
}

// TestResourceReadBudget: a resource read counts against read_bytes_per_day like a tools/call and is refused once the
// budget is used up.
func TestResourceReadBudget(t *testing.T) {
	readBytes = iam.NewBudget("test_resource_read_bytes", 24*time.Hour) // a fresh budget for -count > 1
	o := resourceOptions(&auditSink{})
	o.Engine = costlyEngine{}
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	if _, err := readResource(t, srv.URL, "bytes", "adnek://sites/1/state"); err != nil {
		t.Fatal(err)
	}
	if _, err := readResource(t, srv.URL, "bytes", "adnek://sites/1/state"); err == nil || !strings.Contains(err.Error(), "read per day is used up") {
		t.Errorf("read over the budget: %v", err)
	}
}

func TestSiteStateArgs(t *testing.T) {
	for uri, want := range map[string]string{"adnek://sites/7/state": `{"site_id":7}`, "adnek://sites/0/state": "",
		"adnek://sites/x/state": "", "7/state": "", "other://sites/7/state": "", "adnek://sites/7/state/x": ""} {
		if got, _ := siteStateArgs(uri); string(got) != want {
			t.Errorf("%s: %s, want %q", uri, got, want)
		}
	}
}

// TestResourcesReadonlyAndStdio:/mcp/readonly and stdio serve the resources too (all are reads).
func TestResourcesReadonlyAndStdio(t *testing.T) {
	o := resourceOptions(&auditSink{})
	srv := httptest.NewServer(ReadOnlyHandler(o))
	t.Cleanup(srv.Close)
	if got := uris(t, connect(t, srv.URL, "admin")); len(got) != 4 {
		t.Errorf("readonly resources = %v", got)
	}
	if _, err := readResource(t, srv.URL, "admin", "adnek://sites/1/state"); err != nil {
		t.Errorf("readonly read: %v", err)
	}

	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = ServeStdio(t.Context(), o, "state-only", st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if got := uris(t, cs); !slices.Equal(got, []string{"adnek://org/state", "adnek://sites/{id}/state"}) {
		t.Errorf("stdio resources = %v", got)
	}
	if _, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "adnek://org/state"}); err != nil {
		t.Errorf("stdio read: %v", err)
	}
	if _, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "adnek://catalog"}); err == nil {
		t.Error("stdio read outside the toolsets: allowed")
	}
}

// TestResourcesNotOnEmbed: /mcp/embed offers no resources.
func TestResourcesNotOnEmbed(t *testing.T) {
	env := embedSetup(t)
	cs := connect(t, env.url, env.mint(t, 1, 10, "c-a"))
	if rl, err := cs.ListResources(t.Context(), nil); err == nil && len(rl.Resources) > 0 {
		t.Errorf("embed resources: %v", rl.Resources)
	}
	if _, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "adnek://org/state"}); err == nil {
		t.Error("embed reads adnek://org/state")
	}
}

// TestResourceStepUp: an OAuth token without the mirrored tool's scope gets the insufficient_scope step-up on
// resources/read, as on tools/call.
func TestResourceStepUp(t *testing.T) {
	sink := &auditSink{}
	o := resourceOptions(sink)
	o.Auth, o.OAuth = auth.New(oauthVerifier{}, nil), challenger{}
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	read := func(uri string) *http.Response {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+uri+`"}}`))
		req.Header.Set("Authorization", "Bearer sites-only")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	resp := read("adnek://catalog")
	ch, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if resp.StatusCode != http.StatusForbidden || len(ch) != 1 || ch[0].Params["error"] != "insufficient_scope" || ch[0].Params["scope"] != "stats:read" {
		t.Errorf("catalog with sites:read = %d %+v", resp.StatusCode, ch)
	}
	if e := sink.calls(); len(e) != 1 || e[0].Outcome != audit.Denied || e[0].TargetType != "mcp_resource" {
		t.Errorf("step-up audit %+v", e)
	}
	if resp := read("adnek://sites/1/state"); resp.StatusCode != http.StatusOK {
		t.Errorf("site state with sites:read = %d", resp.StatusCode)
	}
}

// TestBatchRefused (MCPA-11): a JSON-RPC batch is refused with 400 before the SDK, which accepts batches on older
// protocols: scopeGate reads one message, so a batched call would skip the OAuth step-up and its audit entry.
func TestBatchRefused(t *testing.T) {
	o := resourceOptions(&auditSink{})
	o.Auth, o.OAuth = auth.New(oauthVerifier{}, nil), challenger{}
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL,
		strings.NewReader(` [{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"adnek://catalog"}}]`))
	req.Header.Set("Authorization", "Bearer sites-only")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-03-26")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a batch: status %d, want 400", resp.StatusCode)
	}
}
