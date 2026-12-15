//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestP3Writes: the P3 write tools end to end with a real MCP client, approvals and Postgres (MCP concept §7, §8 use
// case 2 steps 5 and 6, §9): an ingest token whose secret only the approver sees, once; delete_site to the trash,
// restore and purge; alerts only to existing, verified destinations; privacy tightened, shortened, never loosened;
// tracking configuration behind an approval.
func TestP3Writes(t *testing.T) {
	h := newHarness(t)
	if _, err := h.db.Pool.Exec(h.ctx, `UPDATE org_policies SET mcp_enabled = true,
		mcp_scope_ceiling = '{stats:read,config:write,sites:create,sites:manage,sites:delete,alerts:write}' WHERE org_id = $1`, h.org); err != nil {
		t.Fatal(err)
	}
	url := h.mcpServer()
	owner := h.login("owner@a.example")
	var ownerID int64
	if err := h.db.Pool.QueryRow(h.ctx, `UPDATE users SET email_verified_at = coalesce(email_verified_at, now())
		WHERE email = 'owner@a.example' RETURNING id`).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	// Claude Code with the owner's personal token (direct): its T2 changes wait for the owner.
	pat := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "claude code", "org_id": h.org,
		"scopes": []string{"stats:read", "config:write", "sites:create", "sites:manage", "sites:delete", "alerts:write"}}))["token"].(string)
	cc := h.mcpClient(url, pat)
	approve := func(r map[string]any) (map[string]any, string) {
		t.Helper()
		id, _ := r["approval_id"].(string)
		if r["status"] != "approval_pending" || r["tier"] != "T2" || id == "" {
			t.Fatalf("not an approval: %v", r)
		}
		rec := h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)
		a := h.expect(http.StatusOK, rec)
		if a["status"] != "approved" {
			t.Fatalf("approved = %v", a)
		}
		return a, rec.Body.String()
	}
	site := fmt.Sprintf("/api/v1/sites/%d", h.site)

	t.Run("ingest token: the secret only on the approval answer", func(t *testing.T) {
		r := tool(t, cc, "request_ingest_token", map[string]any{"site_id": h.site, "name": "Next.js backend"})
		id, _ := r["approval_id"].(string)
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if res := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); res["type"] != "reauth_required" {
			t.Errorf("a secret without a fresh sign-in: %v", res)
		}
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil {
			t.Fatal(err)
		}
		a, raw := approve(r)
		it, _ := a["ingest_token"].(map[string]any)
		secret, _ := it["token"].(string)
		if !strings.HasPrefix(secret, "adks_") || it["env_var"] != "ADNEK_INGEST_TOKEN" || a["step_up"] != true {
			t.Fatalf("approve answer = %s", raw)
		}
		toks, err := h.db.ListTokens(h.ctx, iam.TokenFilter{OrgID: h.org})
		if err != nil {
			t.Fatal(err)
		}
		var tok iam.Token
		for _, x := range toks {
			if x.Name == "Next.js backend" {
				tok = x
			}
		}
		if len(tok.Scopes) != 1 || tok.Scopes[0] != authz.IngestWrite || len(tok.SiteIDs) != 1 || tok.SiteIDs[0] != h.site || tok.ServiceAccountID == 0 {
			t.Errorf("token = %+v", tok)
		}
		// Everything else a client, the owner or an auditor can read: never the secret.
		got := tool(t, cc, "get_approval", map[string]any{"id": id})
		items, _ := got["items"].([]any)
		if len(items) != 1 || fmt.Sprint(items[0].(map[string]any)["result"].(map[string]any)["token_id"]) != fmt.Sprint(tok.ID) {
			t.Errorf("get_approval = %v", got)
		}
		seen := map[string]string{"tool result": jsonText(r), "get_approval": jsonText(got),
			"GET approval":  h.do(owner, http.MethodGet, "/api/v1/approvals/"+id, nil).Body.String(),
			"org approvals": h.do(owner, http.MethodGet, h.orgPath("/approvals?all=true"), nil).Body.String(),
			"audit log":     h.do(owner, http.MethodGet, h.orgPath("/audit-events?limit=500"), nil).Body.String()}
		var rows string
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT coalesce(string_agg(changes::text || coalesce(result::text, ''), ''), '') FROM pending_approvals`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		seen["stored approvals"] = rows
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT coalesce(string_agg(details::text, ''), '') FROM audit_events`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		seen["audit rows"] = rows
		for where, body := range seen {
			if strings.Contains(body, secret) || strings.Contains(body, secret[len(secret)-12:]) {
				t.Errorf("the secret is in the %s", where)
			}
		}
		if !strings.Contains(seen["audit rows"], `"via": "approval"`) {
			t.Error("token.created not audited")
		}
		// Never inside a plan or a proposal.
		if r := tool(t, cc, "apply_config_plan", map[string]any{"plan": []any{map[string]any{"tool": "request_ingest_token",
			"arguments": map[string]any{"site_id": h.site}}}}); r["error"] == nil {
			t.Errorf("ingest token in a plan: %v", r)
		}
	})

	t.Run("delete_site: trash, restore, purge", func(t *testing.T) {
		blog := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/sites", map[string]any{"org_id": h.org, "name": "Blog",
			"domain": "blog.a.example", "timezone": "UTC", "currency": "EUR"}))
		id := uint32(blog["id"].(float64))
		path := fmt.Sprintf("/api/v1/sites/%d", id)
		h.expect(http.StatusForbidden, h.do(c(pat), http.MethodPost, path+"/trash", map[string]any{"confirm_name": "Blog"})) // a token alone never
		approve(tool(t, cc, "delete_site", map[string]any{"site_id": id}))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, path, nil))
		if r := tool(t, cc, "list_sites", map[string]any{}); strings.Contains(jsonText(r), "blog.a.example") {
			t.Errorf("trashed site listed over MCP: %v", r)
		}
		if r := tool(t, cc, "query", map[string]any{"site_ids": []uint32{id}, "metrics": []string{"visits"}, "from": "2026-12-01", "to": "2026-12-02"}); r["error"] == nil {
			t.Errorf("trashed site queried: %v", r)
		}
		reg, err := h.db.ListRegistrySites(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		trashed := false
		for _, s := range reg {
			trashed = trashed || s.ID == id && s.Trashed
		}
		if !trashed {
			t.Error("the collector's registry does not know the site is in the trash")
		}
		trash := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/trash"), nil))["sites"].([]any)
		if len(trash) != 1 || trash[0].(map[string]any)["name"] != "Blog" {
			t.Fatalf("trash = %v", trash)
		}
		h.expect(http.StatusForbidden, h.do(c(pat), http.MethodPost, h.orgPath("/trash/%d/restore", id), nil))
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPost, h.orgPath("/trash/%d/restore", id), nil))
		h.expect(http.StatusOK, h.do(owner, http.MethodGet, path, nil))

		approve(tool(t, cc, "delete_site", map[string]any{"site_id": id}))
		if gone, err := h.db.PurgeTrashedSites(h.ctx, time.Now().Add(-sites.TrashRetention)); err != nil || len(gone) != 0 {
			t.Fatalf("purged too early: %v %v", gone, err)
		}
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sites SET deleted_at = now() - interval '31 days' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		gone, err := h.db.PurgeTrashedSites(h.ctx, time.Now().Add(-sites.TrashRetention))
		if err != nil || len(gone) != 1 || gone[0].ID != id {
			t.Fatalf("purged %v %v", gone, err)
		}
		pending, err := h.db.PendingSiteDeletions(h.ctx)
		if err != nil || len(pending) != 1 || pending[0].ID != id {
			t.Errorf("events of the purged site not queued: %v %v", pending, err)
		}
	})

	t.Run("alerts only to existing, verified destinations", func(t *testing.T) {
		unverified, err := h.svc.CreateUser(h.ctx, iam.NewUser{Email: "new@a.example", Password: pw})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.svc.AddMember(h.ctx, authz.Principal{Kind: authz.KindSystem}, h.org, unverified.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
			t.Fatal(err)
		}
		ch, err := h.db.CreateChannel(h.ctx, notify.Channel{OrgID: h.org, Name: "#ops", Kind: notify.KindSlack, Host: "hooks.slack.com",
			URLSealed: []byte{1}, CreatedBy: ownerID, Language: "en"})
		if err != nil {
			t.Fatal(err)
		}
		alert := map[string]any{"site_id": h.site, "name": "Traffic drop", "metric": "visits", "period": "day", "condition": "below", "threshold": 10}
		for name, targets := range map[string]map[string]any{
			"unverified member":   {"member_ids": []int64{unverified.ID}},
			"unverified channel":  {"channel_ids": []int64{ch.ID}},
			"no such channel":     {"channel_ids": []int64{ch.ID + 99}},
			"not a member at all": {"member_ids": []int64{ownerID + 999}},
		} {
			args := alert
			for k, v := range targets {
				args = withArg(args, k, v)
			}
			if r := tool(t, cc, "save_alert", args); r["error"] == nil || !strings.Contains(fmt.Sprint(r["error"]), "verified") {
				t.Errorf("%s: %v", name, r)
			}
		}
		targets := tool(t, cc, "list_notification_targets", map[string]any{"site_id": h.site})
		if !strings.Contains(jsonText(targets), `"verified":false`) || targets["settings_url"] == nil {
			t.Errorf("targets = %v", targets)
		}
		now := time.Now()
		ch.VerifiedAt = &now
		if _, err := h.db.UpdateChannel(h.ctx, ch); err != nil {
			t.Fatal(err)
		}
		r := tool(t, cc, "save_alert", withArg(withArg(alert, "member_ids", []int64{ownerID}), "channel_ids", []int64{ch.ID}))
		approve(r)
		alerts := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/alerts", nil))["alerts"].([]any)
		if len(alerts) != 1 || alerts[0].(map[string]any)["name"] != "Traffic drop" {
			t.Fatalf("alerts = %v", alerts)
		}
		// Changing the channel's URL makes it unverified again: a test send is refused before it is filed.
		n := notifier(h.db)
		n.Sealer = plainSealer{}
		if _, _, err := n.UpdateChannel(h.ctx, h.org, ch.ID, notify.ChannelPatch{URL: ptr("https://hooks.slack.com/services/T/B/new")}); err != nil {
			t.Fatal(err)
		}
		aid := alerts[0].(map[string]any)["id"]
		if r := tool(t, cc, "send_test_notification", map[string]any{"kind": "alert", "site_id": h.site, "id": aid}); r["error"] == nil {
			t.Errorf("test to a channel whose URL changed: %v", r)
		}
	})

	t.Run("privacy: tighten, shorten, never loosen", func(t *testing.T) {
		tighten := map[string]any{"site_id": h.site, "store_ip_none": true}
		ask := tool(t, cc, "update_privacy", tighten)
		if ask["status"] != "confirmation_required" || ask["tier"] != "T1" {
			t.Fatalf("tighten = %v", ask)
		}
		if r := tool(t, cc, "update_privacy", withArg(tighten, "confirm_token", ask["confirm_token"])); r["status"] != "done" {
			t.Fatalf("confirmed = %v", r)
		}
		approve(tool(t, cc, "update_privacy", map[string]any{"site_id": h.site, "retention_months": 6}))
		p := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/privacy", nil))
		if p["store_ip_none"] != true || p["retention_months"] != float64(6) {
			t.Errorf("privacy = %v", p)
		}
		if r := tool(t, cc, "update_privacy", map[string]any{"site_id": h.site, "store_ip_none": false}); !strings.Contains(fmt.Sprint(r["error"]), "/settings/privacy") {
			t.Errorf("loosen = %v", r)
		}
	})

	t.Run("tracking configuration needs an approval", func(t *testing.T) {
		approve(tool(t, cc, "update_tracking_config", map[string]any{"site_id": h.site, "tracking_host": "adnek.a.example"}))
		if s := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site, nil)); s["tracking_host"] != "adnek.a.example" {
			t.Errorf("site = %v", s)
		}
	})
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func ptr[T any](v T) *T { return &v }

// plainSealer seals nothing (channel URLs in tests).
type plainSealer struct{}

func (plainSealer) Seal(b []byte) ([]byte, error) { return b, nil }
func (plainSealer) Open(b []byte) ([]byte, error) { return b, nil }
