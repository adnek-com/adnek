//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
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

	t.Run("token lifetime and networks", func(t *testing.T) {
		a := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "remote", "allowed_cidrs": []string{"198.51.100.0/24"}})))
		tp := h.orgPath("/service-accounts/%v/tokens", a["id"])
		read := map[string]any{"name": "t", "scopes": []string{"stats:read"}}
		with := func(k string, v any) map[string]any {
			return map[string]any{"name": "t", "scopes": []string{"stats:read"}, k: v}
		}
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, with("expires_in_days", 91)))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, with("never_expires", true)))
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tp, read))
		if tok["expires_at"] == nil {
			t.Error("default agent token never expires")
		}
		// humatest requests come from 127.0.0.1: outside the agent's networks.
		h.expect(http.StatusUnauthorized, h.do(c(tok["token"].(string)), http.MethodGet, "/api/v1/me", nil))

		local := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, agent(map[string]any{"name": "local", "allowed_cidrs": []string{"127.0.0.0/8"}})))
		ltp := h.orgPath("/service-accounts/%v/tokens", local["id"])
		lt := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ltp, with("expires_in_days", 90)))
		h.expect(http.StatusOK, h.do(c(lt["token"].(string)), http.MethodGet, "/api/v1/me", nil))

		// "Never expires" needs the org policy, then works for agents too and is audited.
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET allow_non_expiring_tokens = true WHERE org_id = $1`, h.org); err != nil {
			t.Fatal(err)
		}
		never := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ltp, with("never_expires", true)))
		if never["expires_at"] != nil {
			t.Errorf("never-expiring token = %v", never)
		}
		var flagged bool
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT (details->>'never_expires')::boolean FROM audit_events
			WHERE action = 'token.created' AND target_id = $1`, fmt.Sprint(never["id"])).Scan(&flagged); err != nil || !flagged {
			t.Errorf("audit never_expires = %v (%v)", flagged, err)
		}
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

		rp := h.orgPath("/ai-access/revoke-all")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPost, rp, nil))
		r := h.expect(http.StatusOK, h.do(owner, http.MethodPost, rp, nil))
		if r["grants_revoked"].(float64) != 1 || r["tokens_revoked"].(float64) < 2 {
			t.Errorf("revoke all = %v", r)
		}
		if g := h.expect(http.StatusOK, h.do(owner, http.MethodGet, gp, nil))["grants"].([]any); len(g) != 0 {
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
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"name": "editable 2"})) // other fields as before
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
		h.expect(http.StatusOK, h.do(tok, http.MethodGet, "/api/v1/me", nil))

		// Role lowered below the agent's: suspended; raised again: back.
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"role": "viewer"}))
		suspended("role lowered")
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"role": "analyst"}))
		h.expect(http.StatusOK, h.do(tok, http.MethodGet, "/api/v1/me", nil))

		// Disabled: suspended until enabled.
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"disabled": true}))
		suspended("supervisor disabled")
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPatch, mp, map[string]any{"disabled": false}))
		h.expect(http.StatusOK, h.do(tok, http.MethodGet, "/api/v1/me", nil))

		// Removed: listed in the response, suspended until a new supervisor is assigned.
		r := h.expect(http.StatusOK, h.do(owner, http.MethodDelete, mp, nil))
		if ua := r["unsupervised_agents"].([]any); len(ua) != 1 || ua[0].(map[string]any)["name"] != "supervised" {
			t.Errorf("removal = %v", r)
		}
		suspended("supervisor removed")
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, ap, map[string]any{"supervisor_user_id": ownerID}))
		h.expect(http.StatusOK, h.do(tok, http.MethodGet, "/api/v1/me", nil))

		var reasons []string
		rows, err := h.db.Pool.Query(h.ctx, `SELECT action || ':' || coalesce(details->>'reason', '') FROM audit_events
			WHERE target_type = 'service_account' AND target_id = $1 AND action IN ('service_account.suspended', 'service_account.resumed') ORDER BY id`, fmt.Sprint(a["id"]))
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			reasons = append(reasons, s)
		}
		rows.Close()
		if want := "[service_account.suspended:member_role_changed service_account.suspended:member_disabled service_account.suspended:member_removed service_account.resumed:]"; fmt.Sprint(reasons) != want {
			t.Errorf("audit = %v, want %s", reasons, want)
		}
	})
}
