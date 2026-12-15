//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
)

// TestInviteMemberApproval: invite_member end to end on Postgres (MCP concept §11 P4): the request is an approval
// only; the approver needs a fresh sign-in and members:manage; adnek emails the invitation only once it is approved,
// in the approver's name; the client never sees the link; the role stays within the approver's.
func TestInviteMemberApproval(t *testing.T) {
	h := newHarness(t)
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET mcp_enabled = true,
		mcp_scope_ceiling = '{stats:read,members:invite}' WHERE org_id = $1`, h.org); err != nil {
		t.Fatal(err)
	}
	url := h.mcpServer()
	admin, adminSession := h.member("admin@a.example", authz.RoleAdmin, true)
	pat := h.expect(http.StatusCreated, h.do(adminSession, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "claude",
		"org_id": h.org, "scopes": []string{"stats:read", "members:invite"}}))["token"].(string)
	cc := h.mcpClient(url, pat)
	invites := func(to string) int {
		h.mail.mu.Lock()
		defer h.mail.mu.Unlock()
		n := 0
		for _, m := range h.mail.got {
			if m.Kind == "invite" && m.To == to {
				n++
			}
		}
		return n
	}

	if r := tool(t, cc, "invite_member", map[string]any{"email": "boss@a.example", "role": "owner"}); r["error"] == nil {
		t.Errorf("owner invitation asked for: %v", r)
	}
	r := tool(t, cc, "invite_member", map[string]any{"email": "new@a.example", "role": "analyst",
		"sites": []any{map[string]any{"site_id": h.site, "role": "viewer"}}})
	id, _ := r["approval_id"].(string)
	if r["status"] != "approval_pending" || r["tier"] != "T2" || id == "" {
		t.Fatalf("invite_member = %v", r)
	}
	if invites("new@a.example") != 0 {
		t.Fatal("invitation emailed before the approval")
	}
	view := h.expect(http.StatusOK, h.do(adminSession, http.MethodGet, "/api/v1/approvals/"+id, nil))
	ch := view["changes"].([]any)[0].(map[string]any)
	if view["step_up"] != true || view["can_decide"] != true || ch["diff"].(map[string]any)["object"] != "invitation" ||
		view["title"] != "Create invitation" {
		t.Errorf("approval page = %v", view)
	}

	// A fresh sign-in first.
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	h.expect(http.StatusUnauthorized, h.do(adminSession, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil))
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil {
		t.Fatal(err)
	}
	a := h.expect(http.StatusOK, h.do(adminSession, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil))
	if a["status"] != "approved" || invites("new@a.example") != 1 {
		t.Fatalf("approved = %v, invitations sent %d", a, invites("new@a.example"))
	}
	inv := h.expect(http.StatusOK, h.do(adminSession, http.MethodGet, h.orgPath("/invitations"), nil))["invitations"].([]any)
	if len(inv) != 1 || inv[0].(map[string]any)["role"] != "analyst" || int64(inv[0].(map[string]any)["invited_by"].(float64)) != admin.ID {
		t.Errorf("invitations = %v", inv)
	}
	got := tool(t, cc, "get_approval", map[string]any{"id": id})
	if s := jsonText(got); !strings.Contains(s, "new@a.example") || strings.Contains(s, "token=") || strings.Contains(s, "/invite") {
		t.Errorf("get_approval = %s", s)
	}

	// The approver must still hold members:manage when deciding: demoted in between, nothing is sent.
	r = tool(t, cc, "invite_member", map[string]any{"email": "later@a.example", "role": "viewer"})
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE memberships SET role = 'analyst' WHERE user_id = $1`, admin.ID); err != nil {
		t.Fatal(err)
	}
	h.expect(http.StatusForbidden, h.do(adminSession, http.MethodPost, "/api/v1/approvals/"+r["approval_id"].(string)+"/approve", nil))
	if invites("later@a.example") != 0 {
		t.Error("invitation sent without members:manage")
	}
}
