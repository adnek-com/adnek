package mcpserver

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
)

// TestInviteMember: invite_member is always an approval (T2), also for an agent with direct writes and no
// confirmations; it runs no request (adnek invites when a person approves it), caps the role at admin, needs the
// ceiling tick and is never a plan step or a proposed change; it is offered only when the server sends email.
func TestInviteMember(t *testing.T) {
	o, d := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "UTC", Currency: "EUR"}}},
		Engine: &fakeEngine{}, Auth: auth.New(writeVerifier{}, nil), Audit: &audit.Writer{Store: &auditSink{}}, InviteMail: true})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	args := map[string]any{"email": "New.Person@Example.com", "role": "analyst", "sites": []any{map[string]any{"site_id": 1, "role": "viewer"}}}

	for _, tok := range []string{"inviter", "inviter-agent"} {
		r := writeCall(t, connect(t, srv.URL, tok), "invite_member", args)
		if r.Status != "approval_pending" || r.Tier != "T2" || r.ApprovalURL == "" || r.Diff.Object != "invitation" ||
			r.Diff.Label != "new.person@example.com" {
			t.Errorf("%s: %+v", tok, r)
		}
		a := d.approvals.list[len(d.approvals.list)-1]
		c := a.Changes[0]
		if len(c.Requests) != 0 || c.Invite == nil || c.Invite.Role != authz.RoleAnalyst || c.Perm != authz.MembersInvite ||
			!slices.Equal(c.Invite.Sites, []approval.InviteSite{{SiteID: 1, Role: authz.SiteRoleViewer}}) || !a.StepUp() {
			t.Errorf("%s: approval %+v", tok, a)
		}
		if b, _ := json.Marshal(r); strings.Contains(string(b), "/invite") {
			t.Errorf("%s: result names an invitation link: %s", tok, b)
		}
	}

	cs := connect(t, srv.URL, "inviter")
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{with(args, "role", "owner"), "at most admin"},
		{with(args, "role", "billing"), "at most admin"},
		{with(args, "email", "not an address"), "email"},
		{with(args, "sites", []any{map[string]any{"site_id": 2, "role": "viewer"}}), "not found"},
	} {
		if res, text := call(t, cs, "invite_member", c.args); !res.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%v: %s", c.args, text)
		}
	}
	if r := writeCall(t, cs, "invite_member", with(args, "role", "admin")); r.Status != "approval_pending" {
		t.Errorf("admin: %+v", r)
	}
	if res, _ := call(t, connect(t, srv.URL, "inviter-noceiling"), "invite_member", args); !res.IsError {
		t.Error("invite_member outside the MCP policy ran")
	}
	if res, _ := call(t, connect(t, srv.URL, "pat"), "invite_member", args); !res.IsError {
		t.Error("invite_member without members:invite ran")
	}
	if res, _ := call(t, cs, "propose", map[string]any{"title": "x", "rationale": "y",
		"changes": []any{map[string]any{"tool": "invite_member", "arguments": args}}}); !res.IsError {
		t.Error("invite_member in a proposal")
	}
	if res, _ := call(t, cs, "apply_config_plan", map[string]any{"plan": []any{step("invite_member", args)}}); !res.IsError {
		t.Error("invite_member in a plan")
	}

	// The approver: planned again as the approver with the requester as Agent, both capped by their own roles.
	approver := authz.Principal{Kind: authz.KindUser, UserID: 7, OrgID: 1, Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}}}
	req, _ := writeVerifier{}.VerifyToken(t.Context(), "inviter")
	req.Grants.Orgs[1] = authz.Membership{Role: authz.RoleAnalyst} // demoted since it asked
	approver.Agent = &req
	raw, _ := json.Marshal(with(args, "role", "viewer"))
	if _, err := Replanner(o)(t.Context(), approver, approval.Change{Tool: "invite_member", Args: raw}); err == nil {
		t.Error("planned again for a requester without members:invite")
	}

	o.InviteMail = false
	for _, tool := range listTools(t, o) {
		if tool.Name == "invite_member" {
			t.Error("invite_member offered without email")
		}
	}
}
