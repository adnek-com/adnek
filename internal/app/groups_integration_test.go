//go:build integration

package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/collector"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

type capturePub struct {
	mu  sync.Mutex
	evs []event.Raw
}

func (c *capturePub) Publish(_ context.Context, ev event.Raw) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evs = append(c.evs, ev)
	return nil
}

const groupUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"

// sendEvent posts one tracker event to the running server.
func (s *stack) sendEvent(t *testing.T, body string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(s.ctx, http.MethodPost, s.base+"/api/event", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("User-Agent", groupUA)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /api/event = %d", res.StatusCode)
	}
	time.Sleep(20 * time.Millisecond)
}

// TestCrossSiteVisitorsEndToEnd covers the organization setting on real Postgres and ClickHouse: the owner's
// controller confirmation, the CNIL pause and the include switch; included websites share the cookieless id on the
// same day (and not across days), user ids join across them, an excluded website keeps its own ids; the journeys of a
// group and of All websites and apps see one person moving from the blog to the shop and converting there, a group
// funnel chains the steps across members, and with the setting off it counts each website's visitors apart.
func TestCrossSiteVisitorsEndToEnd(t *testing.T) {
	s := startStack(t)
	tok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(cred{}, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": tok, "email": "admin@g.example",
		"password": pw, "name": "Ada", "org_name": "Org G", "site_name": "Blog", "domain": "blog.g.example", "timezone": "UTC"}))
	blog, org := uint32(r.num("site_id")), uint32(r.body["org_ids"].([]any)[0].(float64))
	a := cred{cookie: s.login("admin@g.example")}
	site := func(name, domain string) uint32 {
		return uint32(s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites",
			map[string]any{"name": name, "domain": domain, "timezone": "UTC", "currency": "EUR"})).num("id"))
	}
	shop, strict, other := site("Shop", "shop.g.example"), site("Strict", "strict.g.example"), site("Other", "other.g.example")
	for _, id := range []uint32{blog, shop, other} {
		s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d/privacy", id), map[string]any{"user_id_enabled": true}))
	}
	s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d/privacy", strict), map[string]any{"preset": "cnil"}))
	goal := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", shop),
		map[string]any{"name": "Purchase", "match_type": "event_name", "match_value": "purchase"})).num("id")

	// The setting: off by default, the confirmation to turn it on, owners only, the paused CNIL website.
	orgPath := fmt.Sprintf("/api/v1/orgs/%d", org)
	if o := s.must(http.StatusOK, s.do(a, http.MethodGet, orgPath, nil)); o.body["controller_confirmed_at"] != nil ||
		o.body["cross_site_visitors"].(map[string]any)["cookieless"] != false {
		t.Errorf("default setting = %s", o.raw)
	}
	all := map[string]any{"cookieless": true, "consented": true, "user_ids": true}
	if r := s.do(a, http.MethodPatch, orgPath, map[string]any{"cross_site_visitors": all}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.raw, "controller") {
		t.Errorf("without confirmation = %d %s, want 422", r.code, r.raw)
	}
	s.member("admin2@g.example", org, authz.RoleAdmin)
	s.must(http.StatusForbidden, s.do(cred{cookie: s.login("admin2@g.example")}, http.MethodPatch, orgPath,
		map[string]any{"cross_site_visitors": all, "controller_confirmed": true})) // owners only
	o := s.must(http.StatusOK, s.do(a, http.MethodPatch, orgPath, map[string]any{"cross_site_visitors": all, "controller_confirmed": true}))
	paused, _ := o.body["cross_site_paused"].([]any)
	if o.body["controller_confirmed_by"] == nil || len(paused) != 1 || paused[0].(map[string]any)["site_id"].(float64) != float64(strict) {
		t.Errorf("setting = %s", o.raw)
	}
	if x := s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d", other), map[string]any{"cross_site": false})); x.body["cross_site"] != false {
		t.Errorf("exclude = %s", x.raw)
	}
	evs := s.must(http.StatusOK, s.do(a, http.MethodGet, orgPath+"/audit-events?limit=50", nil)).raw
	if !strings.Contains(evs, "cross_site.changed") {
		t.Error("the setting change is not audited")
	}
	snippet := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", blog), nil)).str("snippet")
	if !strings.Contains(snippet, "shop.g.example") || strings.Contains(snippet, "other.g.example") {
		t.Errorf("snippet of an included website = %s", snippet)
	}

	// The collector on the real registry and salts, with a clock we control: same day shared, next day not.
	reg := sites.NewRegistry(s.db.ListRegistrySites, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := reg.Refresh(s.ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pub := &capturePub{}
	mux := http.NewServeMux()
	collector.New(collector.Options{Sites: reg, Salts: s.db, Publisher: pub, Now: func() time.Time { return now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Routes(mux)
	vid := func(site uint32, host string) uint64 {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/event",
			strings.NewReader(fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://%s/"}`, site, host)))
		req.RemoteAddr, req.Header["User-Agent"] = "203.0.113.9:4000", []string{groupUA}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("collector = %d %s", rec.Code, rec.Body)
		}
		return pub.evs[len(pub.evs)-1].VisitorID
	}
	day1Blog, day1Shop := vid(blog, "blog.g.example"), vid(shop, "shop.g.example")
	day1Other, day1Strict := vid(other, "other.g.example"), vid(strict, "strict.g.example")
	if day1Blog != day1Shop {
		t.Error("included websites must share the cookieless id on the same day")
	}
	if day1Other == day1Blog || day1Strict == day1Blog {
		t.Error("an excluded or paused website must keep its own id")
	}
	now = now.Add(24 * time.Hour)
	if vid(shop, "shop.g.example") == day1Blog {
		t.Error("the shared id must not join across days")
	}

	// The running server (its registry refreshed on the changes): one browser reads the blog, then buys in the shop;
	// a consented user id on both and on the excluded website.
	ev := func(site uint32, host, extra string) {
		t.Helper()
		typ := `"type":"pageview",`
		if strings.Contains(extra, `"type"`) {
			typ = ""
		}
		s.sendEvent(t, fmt.Sprintf(`{"site":%d,%s"url":"https://%s/"%s}`, site, typ, host, extra))
	}
	ev(blog, "blog.g.example", "")
	ev(shop, "shop.g.example", "")
	ev(shop, "shop.g.example", `,"type":"event","name":"purchase"`)
	ev(other, "other.g.example", "")
	ev(blog, "blog.g.example", `,"consent":true,"vid":"00000000000000a1","uid":"alice"`)
	ev(shop, "shop.g.example", `,"consent":true,"vid":"00000000000000b2","uid":"alice"`)
	ev(other, "other.g.example", `,"consent":true,"vid":"00000000000000c3","uid":"alice"`)

	today := time.Now().UTC().Format("2006-01-02")
	figure := func(ids []uint32, metric string) float64 {
		r := s.do(a, http.MethodPost, "/api/v1/query", map[string]any{"site_ids": ids, "from": today, "to": today, "metrics": []string{metric}})
		rows, _ := r.body["rows"].([]any)
		if r.code != http.StatusOK || len(rows) == 0 {
			return -1
		}
		v, _ := rows[0].([]any)[0].(float64)
		return v
	}
	eventually(t, 30*time.Second, func() error {
		if n := figure([]uint32{blog, shop, other}, "pageviews"); n != 6 {
			return fmt.Errorf("pageviews = %v", n)
		}
		return nil
	})
	if n := figure([]uint32{blog, shop}, "users"); n != 1 {
		t.Errorf("users across included websites = %v, want 1 (user ids hashed per org)", n)
	}
	if n := figure([]uint32{blog, other}, "users"); n != 2 {
		t.Errorf("users blog + excluded website = %v, want 2 (it keeps its per-site hash)", n)
	}

	// A group of the two, its journeys and a funnel across them; All websites and apps.
	g := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites", map[string]any{"kind": "group", "name": "Blog and shop",
		"site_ids": []uint32{blog, shop}}))
	gid := uint32(g.num("id"))
	if f, _ := g.body["features"].([]any); len(f) == 0 || f[0] != "funnels" {
		t.Errorf("new group features = %v", g.body["features"])
	}
	j := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/journeys?site_id=%d&from=%s&to=%s", gid, today, today), nil))
	// Cookieless browser + two consented ids (a1 on the blog, b2 in the shop, not linked by a link click).
	if j.num("people") != 3 || j.num("site_visitors") != 4 || j.num("multi_site") != 1 || j.body["estimated"] != true || j.body["cross_site"] != true {
		t.Errorf("journeys = %s", j.raw)
	}
	flows, _ := j.body["flows"].([]any)
	if len(flows) != 1 || flows[0].(map[string]any)["from"].(float64) != float64(blog) || flows[0].(map[string]any)["people"].(float64) != 1 {
		t.Errorf("flows = %v", flows)
	}
	assists, _ := j.body["assists"].([]any)
	if len(assists) != 1 || assists[0].(map[string]any)["to"].(float64) != float64(shop) || assists[0].(map[string]any)["conversions"].(float64) != 1 {
		t.Errorf("assists = %v", assists)
	}
	s.must(http.StatusUnprocessableEntity, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/journeys?site_id=%d&from=%s&to=%s", blog, today, today), nil))

	def := map[string]any{"mode": "across_visits", "window_seconds": 86400, "from": today, "to": today,
		"steps": []map[string]any{{"type": "path_starts_with", "value": "/", "site_id": blog}, {"type": "goal_id", "value": fmt.Sprint(goal), "site_id": shop}}}
	completed := func() float64 {
		t.Helper()
		f := s.must(http.StatusOK, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/funnels/preview", gid), def))
		steps := f.body["steps"].([]any)
		if steps[1].(map[string]any)["site_id"].(float64) != float64(shop) {
			t.Errorf("result steps do not echo site_id: %s", f.raw)
		}
		return steps[1].(map[string]any)["count"].(float64)
	}
	if n := completed(); n != 1 {
		t.Errorf("group funnel completions = %v, want 1 (the browser chained across members)", n)
	}

	list := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/sites", nil)).body["sites"].([]any)
	var allID uint32
	for _, x := range list {
		if m := x.(map[string]any); m["all"] == true {
			allID = uint32(m["id"].(float64))
			if ids, _ := m["site_ids"].([]any); len(ids) != 4 || m["kind"] != "group" {
				t.Errorf("All websites and apps = %v", m)
			}
		}
	}
	if allID == 0 {
		t.Fatalf("All websites and apps not listed: %v", list)
	}
	ja := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/journeys?site_id=%d&from=%s&to=%s", allID, today, today), nil))
	if ja.num("multi_site") != 1 {
		t.Errorf("journeys of All websites and apps = %s", ja.raw)
	}
	s.must(http.StatusUnprocessableEntity, s.do(a, http.MethodDelete, fmt.Sprintf("/api/v1/sites/%d", allID), map[string]any{"confirm_name": "All websites and apps"}))
	s.must(http.StatusUnprocessableEntity, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d", allID), map[string]any{"site_ids": []uint32{blog, shop}}))
	if p := s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/sites/%d", allID), map[string]any{"features": []string{"ecommerce"}})); p.body["features"].([]any)[0] != "ecommerce" {
		t.Errorf("All features = %s", p.raw)
	}
	// Someone who cannot read every website does not see it.
	u := s.member("some@g.example", org, authz.RoleMember)
	if err := s.svc.SetSiteGrant(s.ctx, authz.Principal{Kind: authz.KindSystem}, org, blog, u.ID, authz.SiteGrant{OrgID: org, Role: authz.SiteRoleViewer}); err != nil {
		t.Fatal(err)
	}
	if l := s.must(http.StatusOK, s.do(cred{cookie: s.login("some@g.example")}, http.MethodGet, "/api/v1/sites", nil)).raw; strings.Contains(l, `"all":true`) {
		t.Errorf("partial reader sees All websites and apps: %s", l)
	}

	// Off: each website's visitors apart, so the steps on two members no longer chain.
	s.must(http.StatusOK, s.do(a, http.MethodPatch, orgPath, map[string]any{"cross_site_visitors": map[string]any{"cookieless": false, "consented": false, "user_ids": false}}))
	if n := completed(); n != 0 {
		t.Errorf("group funnel with the setting off = %v completions, want 0 (per-site visitors)", n)
	}
	if j := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/journeys?site_id=%d&from=%s&to=%s", gid, today, today), nil)); j.body["cross_site"] != false {
		t.Errorf("journeys with the setting off = %s", j.raw)
	}
}

// TestGroupFunnelsEndToEnd covers funnels of a group on real Postgres and ClickHouse: CRUD with its validation
// (steps on members, goal steps naming the member of their goal, across_visits for steps on two members),
// permissions (stats:read on every member to view, funnels:write on every member to edit, partial access 403,
// another org 404), runs with a comparison period and the list headlines, and the cascade when the group is deleted.
func TestGroupFunnelsEndToEnd(t *testing.T) {
	s := startStack(t)
	tok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(cred{}, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": tok, "email": "admin@f.example",
		"password": pw, "name": "Ada", "org_name": "Org F", "site_name": "Blog", "domain": "blog.f.example", "timezone": "UTC"}))
	blog, org := uint32(r.num("site_id")), uint32(r.body["org_ids"].([]any)[0].(float64))
	a := cred{cookie: s.login("admin@f.example")}
	site := func(name, domain string) uint32 {
		return uint32(s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites",
			map[string]any{"name": name, "domain": domain, "timezone": "UTC", "currency": "EUR"})).num("id"))
	}
	shop, other := site("Shop", "shop.f.example"), site("Other", "other.f.example")
	goal := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", shop),
		map[string]any{"name": "Purchase", "match_type": "event_name", "match_value": "purchase"})).num("id")
	blogGoal := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", blog),
		map[string]any{"name": "Read", "match_type": "path_starts_with", "match_value": "/blog/"})).num("id")
	s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/orgs/%d", org), map[string]any{"cross_site_visitors": map[string]any{
		"cookieless": true, "consented": false, "user_ids": false}, "controller_confirmed": true}))
	gid := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites", map[string]any{"kind": "group", "name": "Acme",
		"site_ids": []uint32{blog, shop}})).num("id")
	base := fmt.Sprintf("/api/v1/sites/%d/funnels", gid)
	step := func(site uint32, typ, value string) map[string]any {
		return map[string]any{"site_id": site, "type": typ, "value": value}
	}

	// Create and its validation.
	steps := []map[string]any{{"site_id": blog, "type": "path_starts_with", "value": "/blog/", "label": "Read article"}, step(shop, "goal_id", fmt.Sprint(goal))}
	f := s.must(http.StatusCreated, s.do(a, http.MethodPost, base, map[string]any{"name": "Blog to purchase", "steps": steps, "mode": "across_visits", "window_seconds": 604800}))
	fid := f.num("id")
	s.must(http.StatusConflict, s.do(a, http.MethodPost, base, map[string]any{"name": "Blog to purchase", "steps": steps, "mode": "across_visits", "window_seconds": 604800}))
	for name, bad := range map[string]map[string]any{
		"site outside the group": {"steps": []map[string]any{step(blog, "path_equals", "/"), step(other, "path_equals", "/")}, "mode": "across_visits", "window_seconds": 3600},
		"goal of another site":   {"steps": []map[string]any{step(blog, "path_equals", "/"), step(shop, "goal_id", fmt.Sprint(blogGoal))}, "mode": "across_visits", "window_seconds": 3600},
		"goal without its site":  {"steps": []map[string]any{step(blog, "path_equals", "/"), {"type": "goal_id", "value": fmt.Sprint(goal)}}, "mode": "across_visits", "window_seconds": 3600},
		"two sites in one visit": {"steps": []map[string]any{step(blog, "path_equals", "/"), step(shop, "path_equals", "/")}},
	} {
		bad["name"] = name
		if r := s.do(a, http.MethodPost, base, bad); r.code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, r.code, r.raw)
		}
	}
	if r := s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/funnels", blog), map[string]any{"name": "X",
		"steps": []map[string]any{step(blog, "path_equals", "/"), {"type": "path_equals", "value": "/b"}}}); r.code != http.StatusUnprocessableEntity {
		t.Errorf("site_id on a website's funnel = %d %s, want 422", r.code, r.raw)
	}
	p := s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("%s/%d", base, fid), map[string]any{"window_seconds": 14 * 86400}))
	if p.str("name") != "Blog to purchase" || p.num("window_seconds") != 14*86400 || len(p.body["steps"].([]any)) != 2 {
		t.Errorf("patched = %s", p.raw)
	}
	second := s.must(http.StatusCreated, s.do(a, http.MethodPost, base, map[string]any{"name": "Any shop visit", "mode": "across_visits", "window_seconds": 86400,
		"steps": []map[string]any{step(blog, "path_starts_with", "/"), step(shop, "path_starts_with", "/")}})).num("id")

	// One browser reads the blog, then buys in the shop (cookieless ids shared on the same day).
	s.sendEvent(t, fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://blog.f.example/blog/hello"}`, blog))
	s.sendEvent(t, fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://shop.f.example/"}`, shop))
	s.sendEvent(t, fmt.Sprintf(`{"site":%d,"type":"event","name":"purchase","url":"https://shop.f.example/"}`, shop))
	today := time.Now().UTC().Format("2006-01-02")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	counts := func(r resp, key string) []float64 {
		var out []float64
		src := r.body
		if key != "" {
			src, _ = r.body[key].(map[string]any)
		}
		list, _ := src["steps"].([]any)
		for _, x := range list {
			out = append(out, x.(map[string]any)["count"].(float64))
		}
		return out
	}
	var run resp
	eventually(t, 30*time.Second, func() error {
		run = s.do(a, http.MethodPost, fmt.Sprintf("%s/%d/run", base, fid), map[string]any{"from": today, "to": today, "timezone": "UTC",
			"compare": map[string]any{"from": yesterday, "to": yesterday}})
		if got := counts(run, ""); run.code != http.StatusOK || len(got) != 2 || got[1] != 1 {
			return fmt.Errorf("run = %d %s", run.code, run.raw)
		}
		return nil
	})
	if prev := counts(run, "previous"); len(prev) != 2 || prev[0] != 0 {
		t.Errorf("previous = %v (%s)", prev, run.raw)
	}
	heads := s.must(http.StatusOK, s.do(a, http.MethodPost, base+"/run", map[string]any{"from": today, "to": today,
		"ids": []int64{second, 999999, fid}})).body["funnels"].([]any)
	if len(heads) != 2 || heads[0].(map[string]any)["id"].(float64) != float64(second) ||
		heads[1].(map[string]any)["completed"].(float64) != 1 || heads[1].(map[string]any)["conversion"].(float64) != 1 {
		t.Errorf("headlines = %v", heads)
	}

	// Permissions: viewers read; partial read access is 403; editing needs funnels:write on every member.
	s.member("viewer@f.example", org, authz.RoleViewer)
	v := cred{cookie: s.login("viewer@f.example")}
	s.must(http.StatusOK, s.do(v, http.MethodGet, fmt.Sprintf("%s/%d", base, fid), nil))
	s.must(http.StatusForbidden, s.do(v, http.MethodPost, base, map[string]any{"name": "V", "steps": steps, "mode": "across_visits", "window_seconds": 3600}))
	u := s.member("some@f.example", org, authz.RoleMember)
	grant := func(site uint32, role authz.SiteRole) {
		if err := s.svc.SetSiteGrant(s.ctx, authz.Principal{Kind: authz.KindSystem}, org, site, u.ID, authz.SiteGrant{OrgID: org, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	grant(uint32(gid), authz.SiteRoleAnalyst)
	grant(blog, authz.SiteRoleAnalyst)
	m := cred{cookie: s.login("some@f.example")}
	s.must(http.StatusForbidden, s.do(m, http.MethodGet, base, nil))
	s.must(http.StatusForbidden, s.do(m, http.MethodPost, fmt.Sprintf("%s/%d/run", base, fid), map[string]any{"from": today, "to": today}))
	grant(shop, authz.SiteRoleViewer)
	s.must(http.StatusOK, s.do(m, http.MethodGet, base, nil))
	s.must(http.StatusForbidden, s.do(m, http.MethodPatch, fmt.Sprintf("%s/%d", base, fid), map[string]any{"name": "Mine"}))
	s.must(http.StatusForbidden, s.do(m, http.MethodDelete, fmt.Sprintf("%s/%d", base, fid), nil))
	grant(shop, authz.SiteRoleAnalyst)
	s.must(http.StatusOK, s.do(m, http.MethodPatch, fmt.Sprintf("%s/%d", base, fid), map[string]any{"name": "Mine"}))

	// Another org sees nothing of it.
	orgB, err := s.db.CreateOrg(s.ctx, "Org B")
	if err != nil {
		t.Fatal(err)
	}
	s.member("owner@fb.example", orgB.ID, authz.RoleOwner)
	b := cred{cookie: s.login("owner@fb.example")}
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, base, nil))
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("%s/%d", base, fid), nil))
	s.must(http.StatusNotFound, s.do(b, http.MethodDelete, fmt.Sprintf("%s/%d", base, fid), nil))

	// Delete one funnel, then the group: its funnels go with it.
	s.must(http.StatusNoContent, s.do(a, http.MethodDelete, fmt.Sprintf("%s/%d", base, second), nil))
	s.must(http.StatusNotFound, s.do(a, http.MethodGet, fmt.Sprintf("%s/%d", base, second), nil))
	s.must(http.StatusNoContent, s.do(a, http.MethodDelete, fmt.Sprintf("/api/v1/sites/%d", gid), map[string]any{"confirm_name": "Acme"}))
	var left int
	if err := s.db.Pool.QueryRow(authz.System(s.ctx), "SELECT count(*) FROM funnels WHERE site_id = $1", gid).Scan(&left); err != nil || left != 0 {
		t.Errorf("funnels after the group's deletion = %d, %v", left, err)
	}
}
