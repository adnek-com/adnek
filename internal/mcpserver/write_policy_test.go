package mcpserver

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeExplore struct{ created int }

func (*fakeExplore) Rollups(context.Context, uint32) (map[uint32][]uint32, error) { return nil, nil }
func (*fakeExplore) RollupsByIDs(context.Context, []uint32) (map[uint32][]uint32, error) {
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

// writeVerifier: a personal token and a service token, both with annotations:write; "-on" tokens belong to an org whose
// MCP write policy is on.
type writeVerifier struct{}

func (writeVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	base, on := strings.CutSuffix(tok, "-on")
	p := authz.Principal{OrgID: 1, Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true, MCPWriteEnabled: on}}}
	scopes := []authz.Permission{authz.StatsRead, authz.SitesRead, authz.AnnotationsWrite}
	switch base {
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

func (writeVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// TestWritePolicy: MCP write tools are hidden and refused for every token type while the org's MCP write policy is off,
// and work once it is on.
func TestWritePolicy(t *testing.T) {
	ex := &fakeExplore{}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1}}}, Engine: &fakeEngine{},
		Auth: auth.New(writeVerifier{}, nil), Explore: ex}))
	t.Cleanup(srv.Close)
	args := map[string]any{"site_id": 1, "day": "2026-03-02", "note": "deploy"}
	for _, tok := range []string{"pat", "sat"} {
		cs := connect(t, srv.URL, tok)
		tl, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(tl.Tools, func(x *mcp.Tool) bool { return x.Name == "create_annotation" }) {
			t.Errorf("%s: create_annotation listed while the write policy is off", tok)
		}
		if res, text := call(t, cs, "create_annotation", args); !res.IsError || !strings.Contains(text, "not enabled MCP write tools") {
			t.Errorf("%s: create_annotation with policy off = %v %q", tok, res.IsError, text)
		}

		cs = connect(t, srv.URL, tok+"-on")
		tl, err = cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(tl.Tools, func(x *mcp.Tool) bool { return x.Name == "create_annotation" }) {
			t.Errorf("%s-on: create_annotation not listed", tok)
		}
		if res, text := call(t, cs, "create_annotation", args); res.IsError {
			t.Errorf("%s-on: create_annotation = %q", tok, text)
		}
	}
	if ex.created != 2 {
		t.Errorf("created = %d, want 2", ex.created)
	}
}
