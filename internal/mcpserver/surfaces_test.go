package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
)

// The surfaces (MCP concept §4.1: one registry, four surfaces): every tool, resource and subscription on /mcp,
// /mcp/readonly, /mcp/embed and stdio, for principals each narrowed one way, must agree on what is listed, what a call
// does, what the audit says and whether an OAuth client is offered a step-up. Then the parity fixes: stdio serves the
// Tasks extension, one process shares its keys and subscriptions across endpoints, and a token's approvals,
// confirmations and client_refs are the same over stdio and HTTP.

// matrixIDs gives every matrix token its own credential id, so limits and the refusal audit count per token.
var matrixIDs = struct {
	sync.Mutex
	m map[string]int64
}{m: map[string]int64{}}

func matrixID(tok string) int64 {
	matrixIDs.Lock()
	defer matrixIDs.Unlock()
	id, ok := matrixIDs.m[tok]
	if !ok {
		id = int64(1000 + len(matrixIDs.m))
		matrixIDs.m[tok] = id
	}
	return id
}

// matrixPrincipal resolves "<cred>|<variant>|<arg>": cred sat (a service token of an org 1 admin with visitor data,
// every MCP ceiling area as scopes) or oauth (an OAuth grant of an admin without any scope: every call it may make is
// a step-up), in an org whose MCP ceiling has every area; the variant narrows it one way (matrixVariant).
func matrixPrincipal(tok string) (authz.Principal, error) {
	cred, rest, _ := strings.Cut(tok, "|")
	variant, arg, _ := strings.Cut(rest, "|")
	p := authz.Principal{OrgID: 1, Kind: authz.KindServiceAccount, ServiceAccountID: 5,
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin, VisitorData: true}}},
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: matrixID(tok), Scopes: slices.Clone(authz.MCPCeilingAreas)}}
	switch cred {
	case "sat":
	case "oauth":
		p.Kind, p.UserID, p.ServiceAccountID = authz.KindUser, 7, 0
		p.Cred.Type, p.Cred.Scopes = authz.CredOAuth, []authz.Permission{}
	default:
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	pol := authz.OrgPolicy{MCPEnabled: true, MCPScopeCeiling: authz.MCPCeilingAreas}
	switch variant {
	case "base":
	case "off":
		pol.MCPEnabled = false
	case "suspended": // the identity only, as iam answers a suspended agent's token
		return authz.Principal{OrgID: 1, Kind: p.Kind, UserID: p.UserID, ServiceAccountID: p.ServiceAccountID,
			Cred: authz.Credential{Type: p.Cred.Type, ID: p.Cred.ID}}, iam.ErrAgentUnsupervised
	case "ceiling":
		pol.MCPScopeCeiling = ceilingWithout(authz.Permission(arg))
	case "toolset":
		p.Cred.Restrictions.Toolsets = slices.DeleteFunc(slices.Clone(authz.MCPToolsets), func(s string) bool { return s == arg })
	case "class":
		p.Cred.Restrictions.DenyClasses = []string{arg}
	case "read":
		p.Cred.Restrictions.WriteMode = authz.WriteRead
	default:
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	p.Policies = map[uint32]authz.OrgPolicy{1: pol}
	return p, nil
}

// ceilingWithout is the full MCP ceiling without every area that covers perm.
func ceilingWithout(perm authz.Permission) []authz.Permission {
	return slices.DeleteFunc(slices.Clone(authz.MCPCeilingAreas), func(a authz.Permission) bool {
		return authz.Covers([]authz.Permission{a}, perm)
	})
}

type matrixVerifier struct{}

func (matrixVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	return matrixPrincipal(tok)
}

func (matrixVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// matrixMinters resolve the minting service token of an embed token: its act id is the matrixID of a sat token,
// whose principal (with embed:mint) it gets.
type matrixMinters struct{}

func (matrixMinters) TokenPrincipal(_ context.Context, _ uint32, id int64) (authz.Principal, error) {
	matrixIDs.Lock()
	tok := ""
	for k, v := range matrixIDs.m {
		if v == id {
			tok = k
		}
	}
	matrixIDs.Unlock()
	p, err := matrixPrincipal(tok)
	p.Cred.Scopes = append(p.Cred.Scopes, authz.EmbedMint)
	return p, err
}

// matrixVariant narrows the base principal one way.
type matrixVariant struct{ name, arg string }

func (v matrixVariant) token(cred string) string { return cred + "|" + v.name + "|" + v.arg }

// forbids is the expectation, from the variant alone: whether it takes tool s away.
func (v matrixVariant) forbids(s *ToolSpec) bool {
	switch v.name {
	case "ceiling":
		c := ceilingWithout(authz.Permission(v.arg))
		return !slices.ContainsFunc(s.perms(), func(p authz.Permission) bool { return authz.Covers(c, p) })
	case "toolset": // get_access is in every toolset; apply_config_plan is in config and tracking, one always stays
		return string(s.Toolset) == v.arg && s.Name != "get_access" && s.Name != "apply_config_plan"
	case "class":
		return string(s.Class) == v.arg
	case "read":
		return s.write()
	}
	return false
}

// matrixVariants: the ceiling without each permission a tool needs, every toolset left out, every data class denied,
// write_mode read.
func matrixVariants() []matrixVariant {
	var out []matrixVariant
	var perms []authz.Permission
	for _, s := range registry {
		for _, p := range s.perms() {
			if !slices.Contains(perms, p) {
				perms = append(perms, p)
				out = append(out, matrixVariant{"ceiling", string(p)})
			}
		}
	}
	for _, ts := range authz.MCPToolsets {
		out = append(out, matrixVariant{"toolset", ts})
	}
	for _, c := range []DataClass{ClassAggregate, ClassVisitor, ClassCommerce, ClassErrorText} {
		out = append(out, matrixVariant{"class", string(c)})
	}
	return append(out, matrixVariant{"read", ""})
}

var matrixProfile = iam.EmbedProfile{ID: 1, OrgID: 1, Name: "Matrix", SiteIDs: []uint32{1}, FilterDimension: "props.srv_customer_id",
	Tools: iam.EmbedTools, Classes: []string{"aggregate"}, TTLMinutes: 15, QuotaPerMin: 10000, Enabled: true}

// matrixEnv serves every tool (fullOptions) on the three HTTP endpoints of one Options; stdio is served per session.
type matrixEnv struct {
	o                   Options
	sink                *auditSink
	mcp, readonly, embd string
}

func matrixSetup(t *testing.T) *matrixEnv {
	t.Helper()
	refusalAudit = iam.NewLimiter("mcp_refusal_audit", 0, time.Minute) // fresh for -count > 1
	env := &matrixEnv{sink: &auditSink{}}
	o := fullOptions()
	o.Sites.(fakeSites)[1][0].VisitorLogEnabled = true // the visits:read tools need a site with the visitor log
	o.Auth, o.OAuth, o.Audit = auth.New(matrixVerifier{}, nil), challenger{}, &audit.Writer{Store: env.sink}
	o.Embed = &iam.EmbedAuth{Key: embedTestKey, Profiles: fakeProfiles{1: matrixProfile}, Tokens: matrixMinters{}}
	env.o = o
	for _, h := range []struct {
		url *string
		h   http.Handler
	}{{&env.mcp, Handler(o)}, {&env.readonly, ReadOnlyHandler(o)}, {&env.embd, EmbedHandler(o)}} {
		srv := httptest.NewServer(h.h)
		t.Cleanup(srv.Close)
		*h.url = srv.URL
	}
	return env
}

// embedToken mints an embed token whose minter is sat token tok.
func (env *matrixEnv) embedToken(t *testing.T, tok string) string {
	t.Helper()
	act := matrixID(tok)
	e, _, err := iam.MintEmbed(embedTestKey, matrixProfile, act, "c-"+strconv.FormatInt(act, 10), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// httpRPC posts one JSON-RPC request with bearer tok; msg is the response when the status is 200.
func httpRPC(t *testing.T, url, tok, method string, params map[string]any) (code int, msg map[string]any, body string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, string(raw)
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		sc := bufio.NewScanner(bytes.NewReader(raw))
		sc.Buffer(nil, len(raw)+1) // tools/list is one long line
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				raw = []byte(d)
			}
		}
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("%s: %s", method, raw)
	}
	return resp.StatusCode, msg, string(raw)
}

// matrixSession is a principal on one surface.
type matrixSession struct {
	code      int      // HTTP status of the first request (stdio: 200, or 403 when it refused to start)
	tools     []string // tools/list, sorted
	resources []string // resources/list and resources/templates/list, sorted
	// call calls a tool with empty arguments: refused as a tool error (with its text), or a step-up (HTTP 403
	// insufficient_scope).
	call func(name string) (refused, stepUp bool, text string)
	// read reads a resource: refused, or a step-up.
	read func(uri string) (refused, stepUp bool)
}

func names(list []any, key string) []string {
	out := []string{}
	for _, x := range list {
		out = append(out, x.(map[string]any)[key].(string))
	}
	slices.Sort(out)
	return out
}

func openHTTP(t *testing.T, url, tok string) matrixSession {
	t.Helper()
	code, msg, _ := httpRPC(t, url, tok, "tools/list", map[string]any{})
	s := matrixSession{code: code}
	if code != http.StatusOK {
		return s
	}
	res, _ := msg["result"].(map[string]any)
	tl, _ := res["tools"].([]any)
	s.tools = names(tl, "name")
	for _, m := range []struct{ method, list, key string }{{"resources/list", "resources", "uri"},
		{"resources/templates/list", "resourceTemplates", "uriTemplate"}} {
		if _, msg, _ := httpRPC(t, url, tok, m.method, map[string]any{}); msg["result"] != nil {
			l, _ := msg["result"].(map[string]any)[m.list].([]any)
			s.resources = append(s.resources, names(l, m.key)...)
		}
	}
	slices.Sort(s.resources)
	s.call = func(name string) (bool, bool, string) {
		code, msg, body := httpRPC(t, url, tok, "tools/call", map[string]any{"name": name, "arguments": map[string]any{}})
		if code != http.StatusOK {
			return false, code == http.StatusForbidden && strings.Contains(body, "insufficient_scope"), body
		}
		r, _ := msg["result"].(map[string]any)
		return r != nil && r["isError"] == true, false, body
	}
	s.read = func(uri string) (bool, bool) {
		code, msg, body := httpRPC(t, url, tok, "resources/read", map[string]any{"uri": uri})
		if code != http.StatusOK {
			return false, code == http.StatusForbidden && strings.Contains(body, "insufficient_scope")
		}
		return msg["error"] != nil, false
	}
	return s
}

func openStdio(t *testing.T, o Options, tok string) matrixSession {
	t.Helper()
	if _, err := tokenPrincipalOf(o, tok); err != nil { // ServeStdio refuses to start: before the transport is used
		if err := ServeStdio(t.Context(), o, tok, &mcp.StdioTransport{}); err == nil {
			t.Fatalf("stdio %s started", tok)
		}
		return matrixSession{code: http.StatusForbidden}
	}
	cs := stdioConnect(t, o, tok)
	s := matrixSession{code: http.StatusOK, resources: uris(t, cs)}
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tl.Tools {
		s.tools = append(s.tools, tool.Name)
	}
	slices.Sort(s.tools)
	s.call = func(name string) (bool, bool, string) {
		res, text := call(t, cs, name, map[string]any{})
		return res.IsError, false, text
	}
	s.read = func(uri string) (bool, bool) {
		_, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		return err != nil, false
	}
	return s
}

// tokenPrincipalOf is whether o's verifier accepts tok over MCP (MCP on, not suspended).
func tokenPrincipalOf(o Options, tok string) (authz.Principal, error) {
	p, err := o.Auth.Verifier.VerifyToken(context.Background(), tok)
	if err == nil && !p.Policies[p.OrgID].MCPEnabled {
		err = errMCPOff
	}
	return p, err
}

// stdioConnect serves o over stdio for tok and connects a client.
func stdioConnect(t *testing.T, o Options, tok string) *mcp.ClientSession {
	t.Helper()
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = ServeStdio(t.Context(), o, tok, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// deniedEntry checks that the request before wrote exactly one mcp.tool_called entry, denied, for target.
func deniedEntry(t *testing.T, sink *auditSink, what, target string) {
	t.Helper()
	if e := sink.calls(); len(e) != 1 || e[0].Outcome != audit.Denied || e[0].TargetID != target {
		t.Errorf("%s: audit %+v, want one denied entry for %s", what, e, target)
	}
}

// matrixResources maps each resource URI the matrix reads to its tool; the chart app follows render_chart.
var matrixResources = map[string]string{"adnek://org/state": "get_org_state", "adnek://sites/1/state": "get_site_state",
	"adnek://catalog": "get_catalog"}

// wantResources are the resources a principal that may use tools sees on a surface: those whose tool it may use,
// the chart app with render_chart, the skills over HTTP.
func wantResources(tools []string, skills bool) []string {
	out := []string{}
	for _, r := range resources {
		if slices.Contains(tools, r.tool) {
			out = append(out, r.uri)
		}
	}
	if slices.Contains(tools, "render_chart") {
		out = append(out, chartAppURI)
	}
	if skills {
		out = append(out, slices.Collect(maps.Keys(skillFiles))...)
	}
	slices.Sort(out)
	return out
}

// TestSurfaceMatrix: every registry tool on /mcp, /mcp/readonly, /mcp/embed and stdio, for a base principal and for
// principals narrowed by the MCP ceiling, toolsets, data classes and write_mode read: tools/list shows exactly the
// tools the narrowing leaves; each tool it takes away is refused when called (a tool error, never an OAuth step-up
// for something the policy rules out) and audited once as denied; the resources list follows the tools. MCP off and a
// suspended agent refuse every surface, audited once a minute per credential.
func TestSurfaceMatrix(t *testing.T) {
	env := matrixSetup(t)
	all, reads, embedOK := []string{}, []string{}, []string{}
	for _, s := range registry {
		all = append(all, s.Name)
		if !s.write() {
			reads = append(reads, s.Name)
		}
		if s.EmbedOK {
			embedOK = append(embedOK, s.Name)
		}
	}
	slices.Sort(all)
	slices.Sort(reads)
	slices.Sort(embedOK)
	type surface struct {
		name   string
		base   []string // what the unrestricted principal lists
		skills bool
		creds  []string
		open   func(t *testing.T, tok string) matrixSession
	}
	surfaces := []surface{
		{"/mcp", all, true, []string{"sat", "oauth"}, func(t *testing.T, tok string) matrixSession { return openHTTP(t, env.mcp, tok) }},
		{"/mcp/readonly", reads, true, []string{"sat", "oauth"},
			func(t *testing.T, tok string) matrixSession { return openHTTP(t, env.readonly, tok) }},
		{"/mcp/embed", embedOK, false, []string{"sat"},
			func(t *testing.T, tok string) matrixSession { return openHTTP(t, env.embd, env.embedToken(t, tok)) }},
		{"stdio", all, false, []string{"sat"}, func(t *testing.T, tok string) matrixSession { return openStdio(t, env.o, tok) }},
	}
	env.sink.calls()

	for _, sf := range surfaces {
		for _, cred := range sf.creds {
			// The base principal lists the surface's tools and resources; any other tool is refused and audited.
			base := matrixVariant{"base", ""}
			s := sf.open(t, base.token(cred))
			if !slices.Equal(s.tools, sf.base) {
				t.Errorf("%s %s base: lists %d tools, want %d: missing %v, extra %v", sf.name, cred, len(s.tools), len(sf.base),
					diff(sf.base, s.tools), diff(s.tools, sf.base))
			}
			if want := wantResources(s.tools, sf.skills); sf.name != "/mcp/embed" && !slices.Equal(s.resources, want) {
				t.Errorf("%s %s base: resources %v, want %v", sf.name, cred, s.resources, want)
			}
			for _, name := range diff(all, sf.base) {
				if refused, stepUp, text := s.call(name); !refused || stepUp {
					t.Errorf("%s %s base: %s not listed but not refused: %s", sf.name, cred, name, text)
				}
				deniedEntry(t, env.sink, sf.name+" "+cred+" "+name, name)
			}
			if cred == "oauth" { // without scopes: every listed tool and resource is a step-up, audited as denied
				for _, name := range s.tools {
					if len(specs[name].needs(nil)) == 0 {
						continue // apply_config_plan: the scopes of its steps
					}
					if _, stepUp, text := s.call(name); !stepUp {
						t.Errorf("%s oauth base: %s without its scope: %s, want a step-up", sf.name, name, text)
					}
					deniedEntry(t, env.sink, sf.name+" oauth step-up "+name, name)
				}
				for uri := range matrixResources {
					if _, stepUp := s.read(uri); !stepUp {
						t.Errorf("%s oauth base: %s without its scope, want a step-up", sf.name, uri)
					}
					deniedEntry(t, env.sink, sf.name+" oauth step-up "+uri, uri)
				}
			}

			for _, v := range matrixVariants() {
				what := fmt.Sprintf("%s %s %s %s", sf.name, cred, v.name, v.arg)
				want := slices.DeleteFunc(slices.Clone(sf.base), func(n string) bool { return v.forbids(specs[n]) })
				s := sf.open(t, v.token(cred))
				if !slices.Equal(s.tools, want) {
					t.Errorf("%s: missing %v, extra %v", what, diff(want, s.tools), diff(s.tools, want))
				}
				if w := wantResources(want, sf.skills); sf.name != "/mcp/embed" && !slices.Equal(s.resources, w) {
					t.Errorf("%s: resources %v, want %v", what, s.resources, w)
				}
				for _, name := range diff(sf.base, want) {
					refused, stepUp, text := s.call(name)
					if !refused || stepUp {
						t.Errorf("%s: %s not refused as a tool error (step-up %v): %s", what, name, stepUp, text)
					}
					deniedEntry(t, env.sink, what+" "+name, name)
				}
				if sf.name == "/mcp/embed" {
					continue // no resources on embed (TestResourcesNotOnEmbed)
				}
				for uri, tool := range matrixResources {
					if slices.Contains(want, tool) {
						continue
					}
					if refused, stepUp := s.read(uri); !refused || stepUp {
						t.Errorf("%s: %s read (refused %v, step-up %v)", what, uri, refused, stepUp)
					}
					deniedEntry(t, env.sink, what+" "+uri, uri)
				}
			}
		}
	}

	// MCP off and a suspended agent: every surface refuses before any tool; one denied entry per credential, reason
	// and minute, whichever surface it tried.
	for _, v := range []matrixVariant{{"off", ""}, {"suspended", ""}} {
		for _, sf := range surfaces {
			for _, cred := range sf.creds {
				if s := sf.open(t, v.token(cred)); s.code == http.StatusOK {
					t.Errorf("%s %s %s: connection accepted", sf.name, cred, v.name)
				}
			}
		}
	}
	got := map[string]int{}
	for _, e := range env.sink.calls() {
		if e.Outcome != audit.Denied || e.TargetID != "" {
			t.Errorf("refused connection audit %+v", e)
		}
		got[fmt.Sprintf("%s %d %v", e.CredentialType, e.CredentialID, e.Details["reason"])]++
	}
	want := map[string]int{}
	for _, tok := range []string{"sat|off|", "oauth|off|", "sat|suspended|", "oauth|suspended|"} {
		cred, reason := "service_token", reasonMCPOff
		if strings.HasPrefix(tok, "oauth") {
			cred = "oauth"
		}
		if strings.Contains(tok, "suspended") {
			reason = reasonUnsupervised
		}
		want[fmt.Sprintf("%s %d %v", cred, matrixID(tok), reason)] = 1
	}
	for k, n := range got { // stdio names its own credential type (same token, same minute: no second entry)
		if strings.HasPrefix(k, "stdio ") {
			t.Errorf("refusal audited again over stdio: %s (%d)", k, n)
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("refusal audit = %v, want %v", got, want)
	}
}

// diff is a without the elements of b.
func diff(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(x string) bool { return slices.Contains(b, x) })
}

// TestSurfaceSubscriptions: a subscriptions/listen of a resource is refused (and audited denied with details.subscribe)
// exactly when the narrowing takes the resource's tool away, on /mcp and /mcp/readonly; what is left is acknowledged.
func TestSurfaceSubscriptions(t *testing.T) {
	env := matrixSetup(t)
	for _, url := range []string{env.mcp, env.readonly} {
		for _, v := range append(matrixVariants(), matrixVariant{"base", ""}) {
			tok := v.token("sat")
			var ok []string
			for uri, tool := range matrixResources {
				if !v.forbids(specs[tool]) {
					ok = append(ok, uri)
					continue
				}
				ctx, cancel := context.WithCancel(t.Context())
				if m, _ := nextMsg(t, listenStream(t, ctx, url, tok, uri), 5*time.Second); m == nil || m["error"] == nil {
					t.Errorf("%s %s %s: listen %s: %v, want an error", url, v.name, v.arg, uri, m)
				}
				cancel()
				if e := env.sink.calls(); len(e) != 1 || e[0].Outcome != audit.Denied || e[0].Details["subscribe"] != true {
					t.Errorf("%s %s: listen %s audit %+v", v.name, v.arg, uri, e)
				}
			}
			if len(ok) == 0 {
				continue
			}
			ctx, cancel := context.WithCancel(t.Context())
			if m, _ := nextMsg(t, listenStream(t, ctx, url, tok, ok...), 5*time.Second); m == nil ||
				m["method"] != "notifications/subscriptions/acknowledged" {
				t.Errorf("%s %s %s: listen %v: %v", url, v.name, v.arg, ok, m)
			}
			cancel()
			env.sink.calls()
		}
	}
}

// lifeTokens is the state of the lifecycle test's credentials: "" active, "revoked" or "suspended".
type lifeTokens struct{ m sync.Map }

func (l *lifeTokens) set(tok, state string) { l.m.Store(tok, state) }

// VerifyToken: service tokens "life-…" of an org 1 admin (scopes and ceiling: reports, configuration; embed:mint),
// write_mode propose, unless revoked or suspended.
func (l *lifeTokens) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	return l.principal(tok, matrixID("life:"+tok))
}

func (l *lifeTokens) principal(tok string, id int64) (authz.Principal, error) {
	state, ok := l.m.Load(tok)
	if !ok || state == "revoked" {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	who := authz.Principal{OrgID: 1, Kind: authz.KindServiceAccount, ServiceAccountID: 5,
		Cred: authz.Credential{Type: authz.CredServiceToken, ID: id}}
	if state == "suspended" {
		return who, iam.ErrAgentUnsupervised
	}
	scopes := []authz.Permission{authz.StatsRead, authz.ConfigWrite}
	who.Grants = authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}}
	who.Policies = map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPScopeCeiling: scopes}}
	who.Cred.Scopes = append(scopes, authz.EmbedMint)
	who.Cred.Restrictions.WriteMode = authz.WritePropose
	return who, nil
}

func (l *lifeTokens) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// lifeMinters resolve an embed token's minter (act id) to the lifecycle token of that id.
type lifeMinters struct{ l *lifeTokens }

func (m lifeMinters) TokenPrincipal(_ context.Context, _ uint32, id int64) (authz.Principal, error) {
	var p authz.Principal
	err := iam.ErrUnauthenticated
	m.l.m.Range(func(k, _ any) bool {
		if matrixID("life:"+k.(string)) == id {
			p, err = m.l.principal(k.(string), id)
			return false
		}
		return true
	})
	return p, err
}

// stdioRPC serves o over stdio for tok and returns a raw JSON-RPC client of it, initialized with capabilities caps:
// send returns the response to one request.
func stdioRPC(t *testing.T, o Options, tok string, caps map[string]any) func(method string, params map[string]any) map[string]any {
	t.Helper()
	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = ServeStdio(t.Context(), o, tok, st) }()
	conn, err := ct.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	write := func(m map[string]any) {
		b, _ := json.Marshal(m)
		msg, err := jsonrpc.DecodeMessage(b)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	id := 0
	send := func(method string, params map[string]any) map[string]any {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		id++
		write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		for {
			msg, err := conn.Read(t.Context())
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			b, _ := jsonrpc.EncodeMessage(msg)
			var out map[string]any
			_ = json.Unmarshal(b, &out)
			if out["id"] == float64(id) {
				return out
			}
		}
	}
	if r := send("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": caps,
		"clientInfo": map[string]any{"name": "t", "version": "1"}}); r["error"] != nil {
		t.Fatalf("initialize: %v", r["error"])
	}
	write(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return send
}

var tasksCaps = map[string]any{"extensions": map[string]any{tasksExtension: map[string]any{}}}

// TestStdioTasks (M2): over stdio, export_report answers a client with the Tasks extension with a task, and tasks/get
// and tasks/cancel work with the stdio token (they were refused as unauthenticated); each is audited.
func TestStdioTasks(t *testing.T) {
	sink := &auditSink{}
	o := Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Site A", Timezone: "UTC"}}}, Engine: &outEngine{},
		Auth: auth.New(outVerifier{}, nil), Audit: &audit.Writer{Store: sink}, Reports: &notify.Service{Catalog: semantic.DefaultCatalog()}}
	send := stdioRPC(t, o, "admin", tasksCaps)
	created, _ := send("tools/call", map[string]any{"name": "export_report", "arguments": exportArgs})["result"].(map[string]any)
	id, _ := created["taskId"].(string)
	if created["resultType"] != "task" || id == "" {
		t.Fatalf("export_report over stdio = %v", created)
	}
	var done map[string]any
	for range 100 {
		r := send("tasks/get", map[string]any{"taskId": id})
		if done, _ = r["result"].(map[string]any); done == nil {
			t.Fatalf("tasks/get over stdio: %v", r["error"])
		}
		if done["status"] != "working" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if done["status"] != "completed" {
		t.Fatalf("tasks/get = %v", done)
	}
	if mime, _ := blob(t, done["result"].(map[string]any)); !strings.HasPrefix(mime, "text/csv") {
		t.Errorf("file %s", mime)
	}
	if r := send("tasks/cancel", map[string]any{"taskId": id}); r["result"] == nil {
		t.Errorf("tasks/cancel over stdio: %v", r["error"])
	}
	var tasks []string
	for _, e := range sink.calls() {
		if e.TargetType == "mcp_task" {
			if e.CredentialType != string(authz.CredStdio) || e.Details["tool"] != "export_report" {
				t.Errorf("task audit %+v", e)
			}
			tasks = append(tasks, e.TargetID+":"+e.Outcome)
		}
	}
	if len(tasks) < 2 || tasks[0] != "tasks/get:success" || tasks[len(tasks)-1] != "tasks/cancel:success" {
		t.Errorf("task audit = %v", tasks)
	}
}

// TestSharedAcrossEndpoints (I1): /mcp and /mcp/readonly of one process without ADNEK_SECRET_KEY accept each other's
// cursors and export handles, and one credential's subscriptions count once across both.
func TestSharedAcrossEndpoints(t *testing.T) {
	o := Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Site A", Timezone: "UTC"}}}, Engine: &outEngine{},
		Auth: auth.New(outVerifier{}, nil), Activity: fakeActivity{}, State: fakeState{}}
	full, ro := httptest.NewServer(Handler(o)), httptest.NewServer(ReadOnlyHandler(o))
	t.Cleanup(full.Close)
	t.Cleanup(ro.Close)

	q := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-03", "metrics": []string{"visitors"},
		"dimensions": []string{"channel"}, "limit": 1}
	var page QueryOutput
	result(t, connect(t, full.URL, "admin"), "query", q, &page)
	if page.NextCursor == "" {
		t.Fatal("no next_cursor")
	}
	if res, text := call(t, connect(t, ro.URL, "admin"), "query", with(q, "cursor", page.NextCursor)); res.IsError {
		t.Errorf("/mcp cursor on /mcp/readonly: %s", text)
	}

	var exp ExportOutput
	result(t, connect(t, full.URL, "admin"), "export_report", exportArgs, &exp)
	if res, text := call(t, connect(t, ro.URL, "admin"), "get_export", map[string]any{"report_id": exp.ReportID}); res.IsError {
		t.Errorf("/mcp export on /mcp/readonly: %s", text)
	}

	old := maxSubscriptions
	maxSubscriptions = 2
	t.Cleanup(func() { maxSubscriptions = old })
	ch := listenStream(t, t.Context(), full.URL, "admin", "adnek://org/state", "adnek://catalog")
	if m, _ := nextMsg(t, ch, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
		t.Fatalf("%d URIs on /mcp: %v", maxSubscriptions, m)
	}
	if m, _ := nextMsg(t, listenStream(t, t.Context(), ro.URL, "admin", "adnek://catalog"), 5*time.Second); m == nil || m["error"] == nil {
		t.Errorf("one more on /mcp/readonly: %v, want an error", m)
	}
}

// TestStdioSharesWithHTTP (I2): a token's approvals, confirmations and client_refs are its own over stdio and HTTP
// alike: get_approval over HTTP finds what stdio filed, a confirm_token from stdio confirms over HTTP, a client_ref is
// replayed, and the open-approval cap counts both.
func TestStdioSharesWithHTTP(t *testing.T) {
	sink := &auditSink{}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil), Audit: &audit.Writer{Store: sink}})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)

	agent := stdioConnect(t, o, "agent") // write_mode propose: save_goal files an approval
	filed := writeCall(t, agent, "save_goal", goal)
	if filed.Status != "approval_pending" {
		t.Fatalf("stdio save_goal = %+v", filed)
	}
	var a ApprovalOutput
	result(t, connect(t, srv.URL, "agent"), "get_approval", map[string]any{"id": filed.ApprovalID}, &a)
	if a.Status != approval.Open {
		t.Errorf("get_approval over HTTP of a stdio approval = %+v", a)
	}
	for range approval.MaxOpen - 1 {
		writeCall(t, agent, "save_goal", goal)
	}
	if res, text := call(t, connect(t, srv.URL, "agent"), "save_goal", goal); !res.IsError {
		t.Errorf("approval %d over HTTP after %d over stdio: %s", approval.MaxOpen+1, approval.MaxOpen, text)
	}

	pat := stdioConnect(t, o, "pat")
	asked := writeCall(t, pat, "save_goal", goal)
	if asked.Status != "confirmation_required" {
		t.Fatalf("stdio save_goal = %+v", asked)
	}
	if got := writeCall(t, connect(t, srv.URL, "pat"), "save_goal", with(goal, "confirm_token", asked.ConfirmToken)); got.Status != "done" {
		t.Errorf("stdio confirm_token over HTTP = %+v", got)
	}
	ann := map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy", "client_ref": "deploy-1"}
	if got := writeCall(t, pat, "create_annotation", ann); got.Status != "done" {
		t.Fatalf("stdio create_annotation = %+v", got)
	}
	if got := writeCall(t, connect(t, srv.URL, "pat"), "create_annotation", ann); !got.Replayed {
		t.Errorf("client_ref of stdio over HTTP = %+v, want replayed", got)
	}
	n := 0
	for _, e := range sink.take() { // the audit still names the stdio credential
		if e.Action == "approval.requested" && e.CredentialType == string(authz.CredStdio) {
			n++
		}
	}
	if n != approval.MaxOpen {
		t.Errorf("%d approval.requested entries name stdio, want %d", n, approval.MaxOpen)
	}
}

// TestSkillsListed (I3): resources/list names the skill files resources/read serves, on /mcp and /mcp/readonly.
func TestSkillsListed(t *testing.T) {
	env := matrixSetup(t)
	for _, url := range []string{env.mcp, env.readonly} {
		s := openHTTP(t, url, "sat|base|")
		for uri := range skillFiles {
			if !slices.Contains(s.resources, uri) {
				t.Errorf("%s: %s not listed", url, uri)
			}
			_, msg, _ := httpRPC(t, url, "sat|base|", "resources/read", map[string]any{"uri": uri})
			if msg["result"] == nil {
				t.Errorf("%s: read %s: %v", url, uri, msg["error"])
			}
		}
	}
}

// TestSurfaceLifecycle: revoking or suspending a credential while a subscription stream, an export task, an open
// approval, an embed token and a stdio session of it are live makes each one's next step fail: the stream ends
// (audited denied, details.ended), tasks/get, get_approval and the embed token are refused over HTTP (401 revoked,
// 403 agent_unsupervised suspended), and stdio refuses every request.
func TestSurfaceLifecycle(t *testing.T) {
	oldCheck := listenCheck
	listenCheck = 100 * time.Millisecond
	t.Cleanup(func() { listenCheck = oldCheck })
	refusalAudit = iam.NewLimiter("mcp_refusal_audit", 0, time.Minute)
	sink, toks := &auditSink{}, &lifeTokens{}
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC"}}}, Engine: &outEngine{},
		Auth: auth.New(toks, nil), Audit: &audit.Writer{Store: sink}, Reports: &notify.Service{Catalog: semantic.DefaultCatalog()},
		Embed: &iam.EmbedAuth{Key: embedTestKey, Profiles: fakeProfiles{1: matrixProfile}, Tokens: lifeMinters{toks}}})
	srv, embed := httptest.NewServer(Handler(o)), httptest.NewServer(EmbedHandler(o))
	t.Cleanup(srv.Close)
	t.Cleanup(embed.Close)

	for _, end := range []string{"revoked", "suspended"} {
		tok := "life-" + end
		toks.set(tok, "")
		// Live: a stream, an export task, an open approval, an embed token, a stdio session with an export task.
		stream := listenStream(t, t.Context(), srv.URL, tok, "adnek://org/state")
		if m, _ := nextMsg(t, stream, 5*time.Second); m == nil || m["method"] != "notifications/subscriptions/acknowledged" {
			t.Fatalf("%s: listen: %v", end, m)
		}
		task := rpcResult(t, rpc(t, srv.URL, tok, "tools/call", map[string]any{"name": "export_report", "arguments": exportArgs}))["taskId"]
		var filed WriteResult
		result(t, connect(t, srv.URL, tok), "save_goal", goal, &filed)
		embedTok, _, err := iam.MintEmbed(embedTestKey, matrixProfile, matrixID("life:"+tok), "c-1", time.Now())
		if err != nil || filed.Status != "approval_pending" || task == nil {
			t.Fatalf("%s: setup %v %+v %v", end, err, filed, task)
		}
		if code := status(t, embed.URL, embedTok); code != http.StatusOK {
			t.Fatalf("%s: embed token %d", end, code)
		}
		send := stdioRPC(t, o, tok, tasksCaps)
		stdioTask, _ := send("tools/call", map[string]any{"name": "export_report", "arguments": exportArgs})["result"].(map[string]any)
		if stdioTask["taskId"] == nil {
			t.Fatalf("%s: stdio export %v", end, stdioTask)
		}
		sink.calls()

		toks.set(tok, end)
		want, stdioErr := http.StatusUnauthorized, "ADNEK_TOKEN"
		if end == "suspended" {
			want, stdioErr = http.StatusForbidden, "agent_unsupervised"
		}
		for { // the stream ends at its next check
			m, ok := nextMsg(t, stream, 5*time.Second)
			if !ok {
				break
			}
			if m == nil {
				t.Fatalf("%s: stream still open", end)
			}
		}
		if code, _, body := httpRPC(t, srv.URL, tok, "tasks/get", map[string]any{"taskId": task}); code != want {
			t.Errorf("%s: tasks/get %d %s, want %d", end, code, body, want)
		}
		if code, _, body := httpRPC(t, srv.URL, tok, "tools/call", map[string]any{"name": "get_approval",
			"arguments": map[string]any{"id": filed.ApprovalID}}); code != want {
			t.Errorf("%s: get_approval %d %s, want %d", end, code, body, want)
		}
		if code := status(t, embed.URL, embedTok); code != http.StatusUnauthorized {
			t.Errorf("%s: embed token %d, want 401", end, code)
		}
		for _, m := range []struct {
			method string
			params map[string]any
		}{{"tasks/get", map[string]any{"taskId": stdioTask["taskId"]}}, {"tools/list", map[string]any{}}} {
			e, _ := send(m.method, m.params)["error"].(map[string]any)
			if e == nil || !strings.Contains(fmt.Sprint(e["message"]), stdioErr) {
				t.Errorf("%s: stdio %s: %v, want %q", end, m.method, e, stdioErr)
			}
		}

		var ended, refused int
		for _, e := range sink.calls() {
			switch {
			case e.Details["ended"] == true && e.Outcome == audit.Denied && e.TargetID == "adnek://org/state":
				ended++
			case e.Details["reason"] == reasonUnsupervised:
				refused++
			}
		}
		if ended != 1 || (end == "suspended") != (refused == 1) {
			t.Errorf("%s: %d stream-ended and %d refusal entries", end, ended, refused)
		}
	}
}
