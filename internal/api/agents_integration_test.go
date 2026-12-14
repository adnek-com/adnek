//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// TestAgentsAndAIAccess covers agent identity (MCP concept §5: role at most Analyst, a supervisor who holds the
// agent's rights, group, allowed networks, token lifetime) and the AI access endpoints (org OAuth grants, revoke all).
func TestAgentsAndAIAccess(t *testing.T) {
	h := newHarness(t)
	owner := h.login("owner@a.example")
	viewer, viewerS := h.member("ag-viewer@a.example", authz.RoleViewer, true)
	sp := h.orgPath("/service-accounts")
	var ownerID int64
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT id FROM users WHERE email = 'owner@a.example'`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	agent := func(extra map[string]any) map[string]any {
		b := map[string]any{"name": fmt.Sprintf("agent %d", len(extra)), "kind": "agent", "role": "analyst", "supervisor_user_id": ownerID}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}

	t.Run("identity rules", func(t *testing.T) {
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"supervisor_user_id": 0})))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"role": "admin"})))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"role": "member"}))) // Viewer or Analyst only
		// A viewer cannot supervise an analyst agent (goals:write and more), but can supervise a viewer agent.
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"supervisor_user_id": viewer.ID})))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"supervisor_user_id": 999999})))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, agent(map[string]any{"allowed_cidrs": []string{"not-a-net"}})))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, map[string]any{"name": "ci", "role": "viewer", "group": "x"}))
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPost, sp, agent(nil)))
		a := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{
			"name": "digest", "role": "viewer", "supervisor_user_id": viewer.ID, "group": " paperclip ", "allowed_cidrs": []string{"192.0.2.7", "2001:db8::/32"},
		})))
		if a["group"] != "paperclip" || int64(a["supervisor_user_id"].(float64)) != viewer.ID || fmt.Sprint(a["allowed_cidrs"]) != "[192.0.2.7/32 2001:db8::/32]" {
			t.Errorf("agent = %v", a)
		}
		// An agent never becomes admin; promoting it beyond what its supervisor holds fails too.
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", a["id"]), map[string]any{"role": "admin"}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", a["id"]), map[string]any{"role": "analyst"}))
	})

	t.Run("MCP ceiling takes its areas only", func(t *testing.T) {
		pp := h.orgPath("/policies")
		pol := h.expect(http.StatusOK, h.do(owner, http.MethodGet, pp, nil))
		for _, bad := range [][]string{{"stats:read", "shares:manage"}, {"goals:write"}, {"ingest:write"}} {
			pol["mcp_scope_ceiling"] = bad
			h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPut, pp, pol))
		}
		pol["mcp_scope_ceiling"] = []string{"stats:read", "visits:read", "config:write", "sites:create", "sites:manage", "alerts:write", "members:read", "audit:read"}
		h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol))
		pol["mcp_scope_ceiling"] = []string{"stats:read"}
		h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol))
	})

	t.Run("token lifetime and networks", func(t *testing.T) {
		a := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "remote", "allowed_cidrs": []string{"198.51.100.0/24"}})))
		tp := h.orgPath("/service-accounts/%v/tokens", a["id"])
		read := map[string]any{"name": "t", "scopes": []string{"stats:read"}}
		with := func(k string, v any) map[string]any {
			return map[string]any{"name": "t", "scopes": []string{"stats:read"}, k: v}
		}
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, with("expires_in_days", 91)))
		// Agents are MCP-only: no scope outside the MCP areas (sharing, ingest, IAM).
		for _, sc := range []string{"shares:manage", "ingest:write", "tokens:manage"} {
			h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{sc}}))
		}
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tp, read))
		if tok["expires_at"] == nil {
			t.Error("default agent token never expires")
		}
		// humatest requests come from 127.0.0.1: outside the agent's networks, which is no guessed token.
		if m := h.expect(http.StatusForbidden, h.do(c(tok["token"].(string)), http.MethodGet, "/api/v1/me", nil)); m["type"] != "network_not_allowed" {
			t.Errorf("outside the networks = %v", m)
		}

		local := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "local", "allowed_cidrs": []string{"127.0.0.0/8"}})))
		ltp := h.orgPath("/service-accounts/%v/tokens", local["id"])
		lt := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ltp, with("expires_in_days", 90)))
		// A valid agent token is refused on the REST API: agents use MCP only.
		for _, path := range []string{"/api/v1/me", h.orgPath("/service-accounts")} {
			if m := h.expect(http.StatusForbidden, h.do(c(lt["token"].(string)), http.MethodGet, path, nil)); m["type"] != "agent_mcp_only" {
				t.Errorf("agent token on %s = %v", path, m)
			}
		}

		// "Never expires": owners and admins choose it per agent, whatever the org policy; it is audited with the expiry
		// and restrictions. Other service tokens still need the policy.
		never := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ltp, with("never_expires", true)))
		if never["expires_at"] != nil {
			t.Errorf("never-expiring token = %v", never)
		}
		var flagged bool
		var mode string
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT (details->>'never_expires')::boolean, details->'restrictions'->>'write_mode' FROM audit_events
			WHERE action = 'token.created' AND target_id = $1 AND details ? 'expires_at'`, fmt.Sprint(never["id"])).Scan(&flagged, &mode); err != nil || !flagged || mode != "propose" {
			t.Errorf("audit never_expires = %v, write_mode %q (%v)", flagged, mode, err)
		}
		ci := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{"name": "ci-never", "role": "viewer", "kind": "ci"}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, h.orgPath("/service-accounts/%v/tokens", ci["id"]), with("never_expires", true)))
		// A service token cannot create agents (session only).
		h.expect(http.StatusForbidden, h.do(c(lt["token"].(string)), http.MethodPost, sp, agent(map[string]any{"name": "self"})))
	})

	t.Run("org grants and revoke all", func(t *testing.T) {
		if _, err := h.db.Pool.Exec(h.ctx, `INSERT INTO oauth_clients (client_id, registration, name, redirect_uris)
			VALUES ('https://claude.example/client.json', 'cimd', 'Claude', '{https://claude.example/cb}')`); err != nil {
			t.Fatal(err)
		}
		var gid int64
		if err := h.db.Pool.QueryRow(h.ctx, `INSERT INTO oauth_grants (org_id, user_id, client_id, resource, scopes, refresh_days, expires_at)
			VALUES ($1, $2, 'https://claude.example/client.json', 'https://adnek.test/mcp', '{stats:read}', 30, now() + interval '30 days')
			RETURNING id`, h.org, ownerID).Scan(&gid); err != nil {
			t.Fatal(err)
		}
		gp := h.orgPath("/oauth-grants")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodGet, gp, nil))
		g := h.expect(http.StatusOK, h.do(owner, http.MethodGet, gp, nil))["grants"].([]any)
		if len(g) != 1 || g[0].(map[string]any)["user_email"] != "owner@a.example" || g[0].(map[string]any)["client_host"] != "claude.example" {
			t.Fatalf("grants = %v", g)
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/audit-events?grant_id=%d", gid), nil))

		// Changing a grant's restrictions can loosen them: step-up, audited in the grant's org.
		mp := fmt.Sprintf("/api/v1/me/oauth-grants/%d", gid)
		narrow := map[string]any{"restrictions": map[string]any{"write_mode": "read"}}
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPatch, "/api/v1/me/oauth-grants/999999", narrow))
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if m := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPatch, mp, narrow)); m["type"] != "reauth_required" {
			t.Errorf("stale session = %v", m)
		}
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil {
			t.Fatal(err)
		}
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, narrow))
		var auditOrg uint32
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT org_id FROM audit_events WHERE action = 'oauth.restrictions_changed' AND target_id = $1`,
			fmt.Sprint(gid)).Scan(&auditOrg); err != nil || auditOrg != h.org {
			t.Errorf("restrictions audit org = %d (%v)", auditOrg, err)
		}

		// Revoke all takes the MCP connections and agent tokens; a REST API connection stays.
		if _, err := h.db.Pool.Exec(h.ctx, `INSERT INTO oauth_grants (org_id, user_id, client_id, resource, scopes, refresh_days, expires_at)
			VALUES ($1, $2, 'https://claude.example/client.json', 'https://adnek.test/api/v1', '{stats:read}', 30, now() + interval '30 days')`,
			h.org, ownerID); err != nil {
			t.Fatal(err)
		}
		rp := h.orgPath("/ai-access/revoke-all")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPost, rp, nil))
		r := h.expect(http.StatusOK, h.do(owner, http.MethodPost, rp, nil))
		if r["grants_revoked"].(float64) != 1 || r["tokens_revoked"].(float64) < 2 {
			t.Errorf("revoke all = %v", r)
		}
		if g := h.expect(http.StatusOK, h.do(owner, http.MethodGet, gp, nil))["grants"].([]any); len(g) != 1 ||
			g[0].(map[string]any)["resource"] != "https://adnek.test/api/v1" {
			t.Errorf("grants after revoke all = %v", g)
		}
		var open int
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM api_tokens t JOIN service_accounts sa ON sa.id = t.service_account_id
			WHERE sa.kind = 'agent' AND t.revoked_at IS NULL`).Scan(&open); err != nil || open != 0 {
			t.Errorf("agent tokens left = %d (%v)", open, err)
		}
		h.expect(http.StatusNotFound, h.do(owner, http.MethodDelete, h.orgPath("/oauth-grants/%d", gid), nil))
		ev := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/audit-events?action=ai_access.revoked_all"), nil))["events"].([]any)
		if len(ev) != 1 {
			t.Errorf("revoke all audit = %v", ev)
		}
	})

	t.Run("edit group, supervisor and networks", func(t *testing.T) {
		a := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "editable", "role": "viewer"})))
		ap := h.orgPath("/service-accounts/%v", a["id"])
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, ap, map[string]any{"group": strings.Repeat("x", 51)}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, ap, map[string]any{"supervisor_user_id": 999999}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, ap, map[string]any{"allowed_cidrs": []string{"nope"}}))
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPatch, ap, map[string]any{"group": "x"}))
		// The viewer covers a viewer agent, not an analyst one.
		e := h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"group": " crew ", "supervisor_user_id": viewer.ID,
			"allowed_cidrs": []string{"10.0.0.0/8"}}))
		if e["group"] != "crew" || int64(e["supervisor_user_id"].(float64)) != viewer.ID || fmt.Sprint(e["allowed_cidrs"]) != "[10.0.0.0/8]" || e["unsupervised"] != false {
			t.Errorf("edited agent = %v", e)
		}
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, ap, map[string]any{"role": "analyst"}))
		if e := h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"allowed_cidrs": []string{}})); e["allowed_cidrs"] != nil {
			t.Errorf("cleared networks = %v", e["allowed_cidrs"])
		}
		var details string
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT details::text FROM audit_events WHERE action = 'service_account.updated' AND target_id = $1
			ORDER BY id DESC LIMIT 1`, fmt.Sprint(a["id"])).Scan(&details); err != nil || !strings.Contains(details, `"group": "crew"`) {
			t.Errorf("audit = %s (%v)", details, err)
		}
		// Agent fields are for agents, and need a fresh sign-in like creating.
		ci := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{"name": "ci-edit", "role": "viewer"}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", ci["id"]), map[string]any{"group": "x"}))
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if m := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPatch, ap, map[string]any{"group": "y"})); m["type"] != "reauth_required" {
			t.Errorf("stale session = %v", m)
		}
		// Every change of an agent needs it (its role, visitor data, name), except stopping it.
		for _, b := range []map[string]any{{"name": "editable 2"}, {"role": "viewer"}, {"visitor_data": true}, {"disabled": false}} {
			if m := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPatch, ap, b)); m["type"] != "reauth_required" {
				t.Errorf("stale session, %v = %v", b, m)
			}
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"disabled": true}))
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%v", ci["id"]), map[string]any{"name": "ci 2"})) // not an agent
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("suspended without a supervisor", func(t *testing.T) {
		sup, _ := h.member("ag-sup@a.example", authz.RoleAnalyst, true)
		a := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "supervised", "supervisor_user_id": sup.ID})))
		ap := h.orgPath("/service-accounts/%v", a["id"])
		tok := c(h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ap+"/tokens", map[string]any{"name": "t", "scopes": []string{"stats:read"}}))["token"].(string))
		mp := h.orgPath("/members/%d", sup.ID)
		suspended := func(why string) {
			t.Helper()
			if m := h.expect(http.StatusForbidden, h.do(tok, http.MethodGet, "/api/v1/me", nil)); m["type"] != "agent_unsupervised" {
				t.Errorf("%s: token = %v", why, m)
			}
			for _, sa := range h.expect(http.StatusOK, h.do(owner, http.MethodGet, sp, nil))["service_accounts"].([]any) {
				if sa := sa.(map[string]any); sa["id"] == a["id"] && sa["unsupervised"] != true {
					t.Errorf("%s: listed as %v", why, sa)
				}
			}
		}
		works := func(why string) { // a supervised agent's valid token: refused on REST all the same (MCP only)
			t.Helper()
			if m := h.expect(http.StatusForbidden, h.do(tok, http.MethodGet, "/api/v1/me", nil)); m["type"] != "agent_mcp_only" {
				t.Errorf("%s: token = %v", why, m)
			}
		}
		works("supervised")

		// The supervisor also supervises an agent in a second org, where the owner is owner too.
		orgB, err := h.db.CreateOrg(h.ctx, "Org B")
		if err != nil {
			t.Fatal(err)
		}
		sys := authz.Principal{Kind: authz.KindSystem}
		for _, m := range []struct {
			id   int64
			role authz.OrgRole
		}{{sup.ID, authz.RoleAnalyst}, {ownerID, authz.RoleOwner}} {
			if err := h.svc.AddMember(h.ctx, sys, orgB.ID, m.id, authz.Membership{Role: m.role}); err != nil {
				t.Fatal(err)
			}
		}
		b, err := h.svc.CreateServiceAccount(h.ctx, sys, iam.NewServiceAccount{OrgID: orgB.ID, Name: "elsewhere", Kind: "agent",
			Role: authz.RoleViewer, SupervisorUserID: sup.ID})
		if err != nil {
			t.Fatal(err)
		}

		// Role lowered below the agent's: suspended (once, also when lowered again); raised again: back.
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"role": "viewer"}))
		suspended("role lowered")
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"role": "viewer"}))
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"role": "analyst"}))
		works("role raised")

		// Disabled: suspended until enabled, in both orgs.
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"disabled": true}))
		suspended("supervisor disabled")
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"disabled": false}))
		works("supervisor enabled")

		// Removed: listed in the response, suspended until a new supervisor is assigned.
		r := h.expect(http.StatusOK, h.do(owner, http.MethodDelete, mp, nil))
		if ua := r["unsupervised_agents"].([]any); len(ua) != 1 || ua[0].(map[string]any)["name"] != "supervised" {
			t.Errorf("removal = %v", r)
		}
		suspended("supervisor removed")
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"supervisor_user_id": ownerID}))
		works("new supervisor")

		audited := func(org uint32, id any) string {
			t.Helper()
			var reasons []string
			rows, err := h.db.Pool.Query(h.ctx, `SELECT action || ':' || coalesce(details->>'reason', '') FROM audit_events
				WHERE org_id = $1 AND target_type = 'service_account' AND target_id = $2
				AND action IN ('service_account.suspended', 'service_account.resumed') ORDER BY id`, org, fmt.Sprint(id))
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var s string
				_ = rows.Scan(&s)
				reasons = append(reasons, s)
			}
			return fmt.Sprint(reasons)
		}
		if got, want := audited(h.org, a["id"]), "[service_account.suspended:member_role_changed service_account.resumed:member_role_changed "+
			"service_account.suspended:member_disabled service_account.resumed:member_enabled service_account.suspended:member_removed "+
			"service_account.resumed:]"; got != want {
			t.Errorf("audit = %v, want %s", got, want)
		}
		if got, want := audited(orgB.ID, b.ID), "[service_account.suspended:member_disabled service_account.resumed:member_enabled]"; got != want {
			t.Errorf("audit in the other org = %v, want %s", got, want)
		}
	})
}
