package mcpserver

import (
	"context"
	"errors"
	"io"
	"net/http"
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
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeExplore struct{ created int }

func (*fakeExplore) Groups(context.Context, uint32) (map[uint32][]uint32, error) { return nil, nil }
func (*fakeExplore) GroupsByIDs(context.Context, []uint32) (map[uint32][]uint32, error) {
	return nil, nil
}
func (*fakeExplore) ListCustomReports(context.Context, uint32, uint32, sites.Owner) ([]sites.CustomReport, error) {
	return nil, nil
}
func (*fakeExplore) ListAnnotations(context.Context, uint32, []uint32, string, string, sites.Owner) ([]sites.Annotation, error) {
	return nil, nil
}
func (f *fakeExplore) CreateAnnotation(_ context.Context, a sites.Annotation) (sites.Annotation, error) {
	f.created++
	a.ID = int64(f.created)
	return a, nil
}

// policyCeilings are the org policies of policyVerifier's tokens "<cred>-<policy>".
var policyCeilings = map[string]authz.OrgPolicy{
	"off":    {MCPEnabled: false, MCPScopeCeiling: []authz.Permission{authz.VisitsRead, authz.ConfigWrite}},
	"read":   {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead}}, // the default
	"visits": {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.VisitsRead}},
	"write":  {MCPEnabled: true, MCPScopeCeiling: []authz.Permission{authz.StatsRead, authz.ConfigWrite}},
}

// policyVerifier: a personal token ("pat-…") and a service token ("sat-…") of an admin with visitor data, both with
// stats:read, visits:read and annotations:write; the suffix picks the org policy (policyCeilings).
type policyVerifier struct{}

func (policyVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	cred, mode, _ := strings.Cut(tok, "-")
	if mode == "suspended" { // a valid token of an agent without a supervisor
		return authz.Principal{}, iam.ErrAgentUnsupervised
	}
	pol, ok := policyCeilings[mode]
	if !ok {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	p := authz.Principal{OrgID: 1, Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin, VisitorData: true}}},
		Policies: map[uint32]authz.OrgPolicy{1: pol}}
	scopes := []authz.Permission{authz.StatsRead, authz.VisitsRead, authz.AnnotationsWrite}
	switch cred {
	case "pat":
		p.Kind, p.UserID, p.AAL = authz.KindUser, 7, 2
		p.Cred = authz.Credential{Type: authz.CredPersonalToken, ID: 1, Scopes: scopes}
	case "sat":
		p.Kind, p.ServiceAccountID = authz.KindServiceAccount, 5
		p.Cred = authz.Credential{Type: authz.CredServiceToken, ID: 2, Scopes: scopes}
	default:
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	return p, nil
}

func (policyVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func policyOptions(ex *fakeExplore, sink *auditSink) Options {
	o, _ := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC", VisitorLogEnabled: true}}}, Engine: &fakeEngine{},
		Auth: auth.New(policyVerifier{}, nil), Explore: ex, Visits: fakeVisits{}, Audit: &audit.Writer{Store: sink}})
	return o
}

func listed(t *testing.T, cs *mcp.ClientSession, name string) bool {
	t.Helper()
	tl, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(tl.Tools, func(x *mcp.Tool) bool { return x.Name == name })
}

// TestMCPPolicyAllCredentials: mcp_enabled and the MCP scope ceiling bind personal and service tokens on /mcp, not
// only OAuth grants (MCP concept bugs 1 to 3): MCP off refuses the connection; visitor data and writes need their
// permission in the ceiling, whatever the token's scopes; tools outside the ceiling are not listed.
func TestMCPPolicyAllCredentials(t *testing.T) {
	ex := &fakeExplore{}
	srv := httptest.NewServer(Handler(policyOptions(ex, &auditSink{})))
	t.Cleanup(srv.Close)
	visits := map[string]any{"site_id": 1}
	note := map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy"}
	private := map[string]any{"site_id": 1, "day": "2026-03-02", "note": "mine", "visibility": "private"}
	query := map[string]any{"site_ids": []int{1}, "from": "2026-03-01", "to": "2026-03-01", "metrics": []string{"visitors"}}
	for _, cred := range []string{"pat", "sat"} {
		// MCP off: 403 before any tool runs.
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+cred+"-off")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s with MCP off: %d, want 403", cred, resp.StatusCode)
		}

		// Default ceiling [stats:read]: reports only, even though the token has visits:read and annotations:write.
		cs := connect(t, srv.URL, cred+"-read")
		if res, text := call(t, cs, "query", query); res.IsError {
			t.Errorf("%s-read query: %s", cred, text)
		}
		for _, tool := range []string{"list_visits", "create_annotation"} {
			if listed(t, cs, tool) {
				t.Errorf("%s-read: %s listed", cred, tool)
			}
		}
		if res, text := call(t, cs, "list_visits", visits); !res.IsError || !strings.Contains(text, "MCP policy") {
			t.Errorf("%s-read list_visits: %v %s", cred, res.IsError, text)
		}
		for _, args := range []map[string]any{note, private} {
			if res, text := call(t, cs, "create_annotation", args); !res.IsError || !strings.Contains(text, "MCP policy") {
				t.Errorf("%s-read create_annotation %v: %v %s", cred, args["visibility"], res.IsError, text)
			}
		}

		// visits:read in the ceiling: visitor data, still no writes. (Whether list_visits is listed is not checked here:
		// filterTools tests visits:read on the org resource, which has no visitor log of its own.)
		cs = connect(t, srv.URL, cred+"-visits")
		if listed(t, cs, "create_annotation") {
			t.Errorf("%s-visits: create_annotation listed", cred)
		}
		if res, text := call(t, cs, "list_visits", visits); res.IsError {
			t.Errorf("%s-visits list_visits: %s", cred, text)
		}

		// config:write in the ceiling: writes, no visitor data.
		cs = connect(t, srv.URL, cred+"-write")
		if !listed(t, cs, "create_annotation") || listed(t, cs, "list_visits") {
			t.Errorf("%s-write: tool list wrong", cred)
		}
		for _, args := range []map[string]any{note, private} {
			if res, text := call(t, cs, "create_annotation", args); res.IsError {
				t.Errorf("%s-write create_annotation %v: %s", cred, args["visibility"], text)
			}
		}
	}
	if ex.created != 4 {
		t.Errorf("created = %d, want 4", ex.created)
	}
}

// TestStdioPolicy: stdio runs with CredStdio and Via mcp, so mcp_enabled and the ceiling apply as on /mcp and the
// audit names the stdio credential.
func TestStdioPolicy(t *testing.T) {
	sink := &auditSink{}
	o := policyOptions(&fakeExplore{}, sink)
	if err := ServeStdio(t.Context(), o, "pat-off", &mcp.StdioTransport{}); !errors.Is(err, errMCPOff) {
		t.Fatalf("MCP off: %v", err)
	}
	stdio := func(tok string) *mcp.ClientSession {
		st, ct := mcp.NewInMemoryTransports()
		go func() { _ = ServeStdio(t.Context(), o, tok, st) }()
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	if res, text := call(t, stdio("sat-read"), "list_visits", map[string]any{"site_id": 1}); !res.IsError || !strings.Contains(text, "MCP policy") {
		t.Errorf("stdio, default ceiling, list_visits: %v %s", res.IsError, text)
	}
	if res, text := call(t, stdio("pat-write"), "create_annotation", map[string]any{"site_id": 1, "day": "2026-03-02", "note": "x"}); res.IsError {
		t.Fatalf("stdio create_annotation: %s", text)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].CredentialType != string(authz.CredStdio) {
		t.Errorf("audit = %+v", ev)
	}
}

// post sends one JSON-RPC request to url with the bearer token tok.
func post(t *testing.T, url, tok, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestRefusedConnections: a suspended agent's token gets agent_unsupervised on /mcp and stdio (not an invalid token),
// and requests refused because the org has MCP off are audited, once a minute per credential (L11).
func TestRefusedConnections(t *testing.T) {
	refusalAudit = iam.NewLimiter("mcp_refusal_audit", 0, time.Minute) // fresh for -count > 1
	sink := &auditSink{}
	srv := httptest.NewServer(Handler(policyOptions(&fakeExplore{}, sink)))
	t.Cleanup(srv.Close)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	if code, body := post(t, srv.URL, "sat-suspended", list); code != http.StatusForbidden || !strings.Contains(body, "agent_unsupervised") {
		t.Errorf("suspended agent on /mcp: %d %s", code, body)
	}
	if err := ServeStdio(t.Context(), Options{Auth: auth.New(policyVerifier{}, nil)}, "sat-suspended", &mcp.StdioTransport{}); err == nil ||
		!strings.Contains(err.Error(), "agent_unsupervised") {
		t.Errorf("suspended agent on stdio: %v", err)
	}

	for range 3 {
		if code, _ := post(t, srv.URL, "sat-off", list); code != http.StatusForbidden {
			t.Fatalf("MCP off: %d", code)
		}
	}
	post(t, srv.URL, "pat-off", list)
	var off []audit.Event
	for _, e := range sink.calls() {
		if e.Outcome == audit.Denied && e.Details["reason"] == "mcp_off" {
			off = append(off, e)
		}
	}
	if len(off) != 2 || off[0].CredentialID != 2 || off[1].CredentialID != 1 || off[0].OrgID != 1 {
		t.Errorf("MCP off audit = %+v, want one entry per credential", off)
	}
}
