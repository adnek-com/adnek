//go:build integration

package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/notify"
)

// TestOutbound: alerts, scheduled reports, event webhooks and test sends over MCP with a real MCP client, approvals
// and Postgres (MCP concept §3 principles 4 and 5, §6.4, §6.7, §7 "Nach außen"): channels are verified by a person's
// test only; the approver's diff names every destination; nothing a client or the approval rows keep holds a
// recipient's address; what is sent must be data the client may read; an approval whose destination or site went
// away is stale; reports are checked per site, as the REST API does.
func TestOutbound(t *testing.T) {
	h := newHarness(t)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := h.db.Pool.Exec(h.ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE org_policies SET mcp_enabled = true, mcp_scope_ceiling = '{stats:read,alerts:write,members:read}' WHERE org_id = $1`, h.org)
	url := h.mcpServer()
	owner := h.login("owner@a.example")
	const ownerEmail = "owner@a.example"
	var ownerID int64
	if err := h.db.Pool.QueryRow(h.ctx, `UPDATE users SET email_verified_at = coalesce(email_verified_at, now()), name = 'Olga Owner'
		WHERE email = $1 RETURNING id`, ownerEmail).Scan(&ownerID); err != nil {
		t.Fatal(err)
	}
	token := func(cr c, scopes ...string) string {
		t.Helper()
		return h.expect(http.StatusCreated, h.do(cr, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "claude", "org_id": h.org,
			"scopes": scopes}))["token"].(string)
	}
	pat := token(owner, "stats:read", "alerts:write") // no members:read: members by masked email only
	cc := h.mcpClient(url, pat)
	pending := func(r map[string]any) string {
		t.Helper()
		id, _ := r["approval_id"].(string)
		if r["status"] != "approval_pending" || r["tier"] != "T2" || id == "" {
			t.Fatalf("not an approval: %v", r)
		}
		return id
	}
	approve := func(cr c, r map[string]any) string {
		t.Helper()
		id := pending(r)
		if a := h.expect(http.StatusOK, h.do(cr, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); a["status"] != "approved" {
			t.Fatalf("approved = %v", a)
		}
		return id
	}
	field := func(id, name string) any { // the after value of a field of the approval's first change
		t.Helper()
		a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+id, nil))
		for _, f := range a["changes"].([]any)[0].(map[string]any)["diff"].(map[string]any)["fields"].([]any) {
			if f := f.(map[string]any); f["field"] == name {
				return f["after"]
			}
		}
		return nil
	}
	site := fmt.Sprintf("/api/v1/sites/%d", h.site)

	// A webhook receiver; onPost runs while a delivery is on its way.
	var mu sync.Mutex
	var onPost func()
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		f := onPost
		mu.Unlock()
		if f != nil {
			f()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(hook.Close)
	ch, err := h.db.CreateChannel(h.ctx, notify.Channel{OrgID: h.org, Name: "#ops", Kind: notify.KindWebhook, Host: "hooks.a.example",
		URLSealed: []byte(hook.URL), SecretSealed: []byte("whsec"), CreatedBy: ownerID, Language: "en"})
	if err != nil {
		t.Fatal(err)
	}
	chPath := h.orgPath("/notification-channels/%d/test", ch.ID)
	channel := func() notify.Channel {
		t.Helper()
		c, err := h.db.GetChannel(h.ctx, h.org, ch.ID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	n := notifier(h.db)
	newURL := func(u string) { // as a person changes it in Settings (clears verified_at); errors only: also runs in the receiver
		if _, _, err := n.UpdateChannel(h.ctx, h.org, ch.ID, notify.ChannelPatch{URL: &u}); err != nil {
			t.Error(err)
		}
	}
	restore := func() { // back to the receiver (an http:// URL the API would refuse), not verified
		t.Helper()
		exec(`UPDATE notification_channels SET url_sealed = $1, verified_at = NULL WHERE id = $2`, []byte(hook.URL), ch.ID)
	}

	t.Run("a channel is verified by a person's test of the URL it has", func(t *testing.T) {
		if d := h.expect(http.StatusOK, h.do(c(pat), http.MethodPost, chPath, nil)); d["status"] != "sent" || channel().VerifiedAt != nil {
			t.Errorf("a token's test verified the channel: %v", d)
		}
		// The URL changes while the owner's test is on its way: the new URL stays, and it is not verified.
		mu.Lock()
		onPost = func() { newURL("https://hooks.a.example/new") }
		mu.Unlock()
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, chPath, nil))
		mu.Lock()
		onPost = nil
		mu.Unlock()
		if got := channel(); string(got.URLSealed) != "https://hooks.a.example/new" || got.VerifiedAt != nil {
			t.Errorf("after a concurrent change: url %s, verified_at %v", got.URLSealed, got.VerifiedAt)
		}
		restore()
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, chPath, nil))
		if channel().VerifiedAt == nil {
			t.Fatal("the owner's test did not verify the channel")
		}
	})

	alert := map[string]any{"site_id": h.site, "name": "Traffic drop", "metric": "visits", "period": "day", "condition": "below",
		"threshold": 10, "member_ids": []int64{ownerID}, "channel_ids": []int64{ch.ID}}
	t.Run("save_alert, then a test send: named destinations, no recipient addresses", func(t *testing.T) {
		targets := tool(t, cc, "list_notification_targets", map[string]any{"site_id": h.site})
		if s := jsonText(targets); strings.Contains(s, ownerEmail) || strings.Contains(s, "Olga") || !strings.Contains(s, `"o***@a.example"`) {
			t.Errorf("targets without members:read = %s", s)
		}
		withNames := tool(t, h.mcpClient(url, token(owner, "stats:read", "alerts:write", "members:read")), "list_notification_targets",
			map[string]any{"site_id": h.site})
		if s := jsonText(withNames); strings.Contains(s, ownerEmail) || !strings.Contains(s, "Olga Owner") {
			t.Errorf("targets with members:read = %s", s)
		}

		id := approve(owner, tool(t, cc, "save_alert", alert))
		if m, ch := fmt.Sprint(field(id, "members")), fmt.Sprint(field(id, "channels")); m != "[o***@a.example]" ||
			ch != "[#ops (webhook, hooks.a.example)]" || field(id, "metric") != "visits" || field(id, "condition") != "below" {
			t.Errorf("diff: members %s, channels %s, metric %v", m, ch, field(id, "metric"))
		}
		alerts := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/alerts", nil))["alerts"].([]any)
		if len(alerts) != 1 {
			t.Fatalf("alerts = %v", alerts)
		}
		test := approve(owner, tool(t, cc, "send_test_notification", map[string]any{"kind": "alert", "site_id": h.site,
			"id": alerts[0].(map[string]any)["id"]}))
		got := tool(t, cc, "get_approval", map[string]any{"id": test})
		ds := got["items"].([]any)[0].(map[string]any)["result"].(map[string]any)["deliveries"].([]any)
		var kinds []string
		for _, d := range ds {
			d := d.(map[string]any)
			if _, ok := d["target"]; ok || d["status"] == nil {
				t.Errorf("delivery = %v", d)
			}
			kinds = append(kinds, fmt.Sprint(d["kind"], ":", d["status"]))
		}
		slices.Sort(kinds)
		if fmt.Sprint(kinds) != "[email:failed webhook:sent]" { // no SMTP in the tests
			t.Errorf("deliveries = %v", kinds)
		}
		var rows string
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT coalesce(string_agg(changes::text || coalesce(result::text, ''), ''), '') FROM pending_approvals`).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		page := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+test, nil))
		resolved := page["resolved"] // the approver's own view (members:read): only here
		delete(page, "resolved")
		for where, body := range map[string]string{"get_approval": jsonText(got), "stored approvals": rows,
			"GET approval's diff": jsonText(page),
			"org approvals":       h.do(owner, http.MethodGet, h.orgPath("/approvals?all=true"), nil).Body.String()} {
			if strings.Contains(body, ownerEmail) {
				t.Errorf("a recipient's address is in the %s", where)
			}
		}
		if s := jsonText(resolved); !strings.Contains(s, `"Olga Owner (owner@a.example)"`) {
			t.Errorf("the approval page's names = %s", s)
		}
	})

	t.Run("the approval page names recipients with the viewer's rights; the requester's diff stays masked", func(t *testing.T) {
		stored := func(id string) string {
			t.Helper()
			var s string
			if err := h.db.Pool.QueryRow(h.ctx, `SELECT changes::text FROM pending_approvals WHERE id = $1`, id).Scan(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}
		page := func(cr c, id string) (map[string]any, map[string]any) { // the approval and its resolved names
			t.Helper()
			a := h.expect(http.StatusOK, h.do(cr, http.MethodGet, "/api/v1/approvals/"+id, nil))
			r, _ := a["resolved"].(map[string]any)
			return a, r
		}
		memberRef, channelRef := fmt.Sprintf("member:%d", ownerID), fmt.Sprintf("channel:%d", ch.ID)

		// The owner approves a request of their token without members:read: names for the owner only.
		id := pending(tool(t, cc, "save_alert", withArg(alert, "name", "Named")))
		row := stored(id)
		a, names := page(owner, id)
		if names[memberRef] != "Olga Owner (owner@a.example)" || names[channelRef] != "#ops (webhook, hooks.a.example)" || len(names) != 2 {
			t.Errorf("resolved for the owner = %v", names)
		}
		for _, f := range a["changes"].([]any)[0].(map[string]any)["diff"].(map[string]any)["fields"].([]any) {
			if f := f.(map[string]any); f["field"] == "members" && (fmt.Sprint(f["after"]) != "[o***@a.example]" || fmt.Sprint(f["after_refs"]) != "["+memberRef+"]") {
				t.Errorf("the page's diff = %v", f)
			}
		}
		got := jsonText(tool(t, cc, "get_approval", map[string]any{"id": id}))
		if strings.Contains(got, "resolved") || strings.Contains(got, ownerEmail) || strings.Contains(got, "Olga") || !strings.Contains(got, memberRef) {
			t.Errorf("get_approval = %s", got)
		}
		if s := h.do(owner, http.MethodGet, h.orgPath("/approvals"), nil).Body.String(); strings.Contains(s, "resolved") || strings.Contains(s, ownerEmail) {
			t.Errorf("org approvals = %s", s)
		}
		if s := h.do(owner, http.MethodGet, "/api/v1/me/approvals", nil).Body.String(); strings.Contains(s, "resolved") || strings.Contains(s, ownerEmail) {
			t.Errorf("my approvals = %s", s)
		}
		// A token never reads the approval page's answer, so never the names.
		h.expect(http.StatusForbidden, h.do(c(pat), http.MethodGet, "/api/v1/approvals/"+id, nil))
		if after := stored(id); after != row || strings.Contains(after, ownerEmail) || strings.Contains(after, "Olga") {
			t.Errorf("stored diff changed by reading it:\n%s\n%s", row, after)
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/deny", nil))

		// A viewer (site admin, no members:read) approving their own request sees the channel, the member masked.
		v, vs := h.member("viewer@a.example", authz.RoleViewer, true)
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPut, h.orgPath("/members/%d/sites/%d", v.ID, h.site), map[string]any{"role": "site_admin"}))
		id = pending(tool(t, h.mcpClient(url, token(vs, "stats:read", "alerts:write")), "save_alert", withArg(alert, "name", "Viewer's")))
		row = stored(id)
		if _, names := page(vs, id); names[memberRef] != nil || names[channelRef] != "#ops (webhook, hooks.a.example)" {
			t.Errorf("resolved for a viewer = %v", names)
		}
		if after := stored(id); after != row {
			t.Error("stored diff changed by reading it")
		}
		h.expect(http.StatusOK, h.do(vs, http.MethodPost, "/api/v1/approvals/"+id+"/deny", nil))
	})

	t.Run("save_webhook and save_scheduled_report", func(t *testing.T) {
		id := approve(owner, tool(t, cc, "save_webhook", map[string]any{"site_id": h.site, "channel_id": ch.ID, "events": []string{"goal"}}))
		if fmt.Sprint(field(id, "channel")) != "[#ops (webhook, hooks.a.example)]" {
			t.Errorf("webhook diff channel = %v", field(id, "channel"))
		}
		if w := h.expect(http.StatusOK, h.do(owner, http.MethodGet, site+"/webhooks", nil))["webhooks"].([]any); len(w) != 1 {
			t.Errorf("webhooks = %v", w)
		}
		report := map[string]any{"name": "Weekly", "site_ids": []uint32{h.site}, "period": "weekly", "timezone": "UTC",
			"sections": []any{map[string]any{"kind": "kpis", "metrics": []string{"visits"}}}, "member_ids": []int64{ownerID}}
		id = approve(owner, tool(t, cc, "save_scheduled_report", report))
		if fmt.Sprint(field(id, "members")) != "[o***@a.example]" {
			t.Errorf("report diff members = %v", field(id, "members"))
		}
		reports := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/reports"), nil))["reports"].([]any)
		if len(reports) != 1 || reports[0].(map[string]any)["name"] != "Weekly" {
			t.Fatalf("reports = %v", reports)
		}
		test := approve(owner, tool(t, cc, "send_test_notification", map[string]any{"kind": "scheduled_report", "id": reports[0].(map[string]any)["id"]}))
		got := tool(t, cc, "get_approval", map[string]any{"id": test})
		if s := jsonText(got["items"]); strings.Contains(s, ownerEmail) || !strings.Contains(s, `"deliveries":[{"error"`) {
			t.Errorf("report test items = %s", s)
		}
	})

	t.Run("what is sent must be data the client may read", func(t *testing.T) {
		exec(`UPDATE org_policies SET mcp_deny_classes = '{commerce,error_text}' WHERE org_id = $1`, h.org)
		for name, c := range map[string]struct {
			tool string
			args map[string]any
		}{
			"revenue alert":       {"save_alert", withArg(alert, "metric", "revenue")},
			"new error groups":    {"save_alert", withArg(withArg(alert, "condition", "new_error_group"), "metric", "")},
			"order webhook":       {"save_webhook", map[string]any{"site_id": h.site, "channel_id": ch.ID, "events": []string{"goal", "order"}}},
			"error group webhook": {"save_webhook", map[string]any{"site_id": h.site, "channel_id": ch.ID, "events": []string{"error_group"}}},
			"revenue report": {"save_scheduled_report", map[string]any{"name": "Money", "site_ids": []uint32{h.site}, "period": "weekly",
				"timezone": "UTC", "sections": []any{map[string]any{"kind": "kpis", "metrics": []string{"revenue"}}}, "member_ids": []int64{ownerID}}},
		} {
			if r := tool(t, cc, c.tool, c.args); !strings.Contains(fmt.Sprint(r["error"]), "data out of adnek") {
				t.Errorf("%s: %v", name, r)
			}
		}
		// goal.reached carries one visit's channel, referrer, UTM, country, device and page: visitor data.
		exec(`UPDATE org_policies SET mcp_deny_classes = '{visitor}' WHERE org_id = $1`, h.org)
		if r := tool(t, cc, "save_webhook", map[string]any{"site_id": h.site, "channel_id": ch.ID, "events": []string{"goal"}}); !strings.Contains(fmt.Sprint(r["error"]), "visitor data out of adnek") {
			t.Errorf("goal webhook with visitor denied: %v", r)
		}
		// Asked while allowed, denied before the approval: the approval stays open, nothing runs.
		exec(`UPDATE org_policies SET mcp_deny_classes = '{}' WHERE org_id = $1`, h.org)
		id := pending(tool(t, cc, "save_webhook", map[string]any{"site_id": h.site, "channel_id": ch.ID, "events": []string{"refund"}}))
		exec(`UPDATE org_policies SET mcp_deny_classes = '{commerce}' WHERE org_id = $1`, h.org)
		if res := h.expect(http.StatusForbidden, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); !strings.Contains(fmt.Sprint(res["detail"]), "commerce") {
			t.Errorf("approve = %v", res)
		}
		if a := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/approvals/"+id, nil)); a["status"] != "open" {
			t.Errorf("approval = %v", a["status"])
		}
		exec(`UPDATE org_policies SET mcp_deny_classes = '{}' WHERE org_id = $1`, h.org)
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/deny", nil))
	})

	t.Run("a channel that lost its verification makes the approval stale", func(t *testing.T) {
		id := pending(tool(t, cc, "save_alert", withArg(withArg(alert, "name", "Via #ops"), "member_ids", []int64{})))
		newURL("https://hooks.a.example/moved")
		if res := h.expect(http.StatusConflict, h.do(owner, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); res["type"] != "stale" {
			t.Errorf("approve = %v", res)
		}
		restore()
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, chPath, nil))
	})

	t.Run("a site-scoped member: reports checked per site, a trashed site is stale", func(t *testing.T) {
		m, ms := h.member("sites@a.example", authz.RoleViewer, true) // site admin of two sites only
		blog := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/sites", map[string]any{"org_id": h.org, "name": "Blog",
			"domain": "blog.a.example", "timezone": "UTC", "currency": "EUR"}))
		blogID := uint32(blog["id"].(float64))
		for _, s := range []uint32{h.site, blogID} {
			h.expect(http.StatusNoContent, h.do(owner, http.MethodPut, h.orgPath("/members/%d/sites/%d", m.ID, s), map[string]any{"role": "site_admin"}))
		}
		mc := h.mcpClient(url, token(ms, "stats:read", "alerts:write"))
		approve(ms, tool(t, mc, "save_scheduled_report", map[string]any{"name": "Mine", "site_ids": []uint32{h.site, blogID}, "period": "daily",
			"timezone": "UTC", "sections": []any{map[string]any{"kind": "kpis", "metrics": []string{"visits"}}}, "member_ids": []int64{m.ID}}))

		// Asked before the site went to the trash: stale (409), whoever asked and approves.
		restricted := h.mcpClient(url, h.expect(http.StatusCreated, h.do(ms, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "blog only",
			"org_id": h.org, "scopes": []string{"stats:read", "alerts:write"}, "site_ids": []uint32{blogID}}))["token"].(string))
		blogAlert := map[string]any{"site_id": blogID, "name": "Blog drop", "metric": "visits", "period": "day", "condition": "below",
			"threshold": 1, "member_ids": []int64{m.ID}}
		asked := map[string]c{
			pending(tool(t, mc, "save_alert", blogAlert)):                                          ms,
			pending(tool(t, restricted, "save_alert", blogAlert)):                                  ms,
			pending(tool(t, cc, "save_alert", withArg(blogAlert, "member_ids", []int64{ownerID}))): owner,
			pending(tool(t, mc, "save_scheduled_report", map[string]any{"name": "Blog", "site_ids": []uint32{blogID}, "period": "daily",
				"timezone": "UTC", "sections": []any{map[string]any{"kind": "kpis", "metrics": []string{"visits"}}}, "member_ids": []int64{m.ID}})): ms,
		}
		h.expect(http.StatusNoContent, h.do(owner, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/trash", blogID), map[string]any{"confirm_name": "Blog"}))
		for id, approver := range asked {
			if res := h.expect(http.StatusConflict, h.do(approver, http.MethodPost, "/api/v1/approvals/"+id+"/approve", nil)); res["type"] != "stale" {
				t.Errorf("approve after the site went to the trash = %v", res)
			}
		}
	})
}
