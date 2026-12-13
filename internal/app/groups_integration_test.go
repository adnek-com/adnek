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

// TestSiteGroupsEndToEnd covers site groups on real Postgres and ClickHouse: the controller
// confirmation and the preset conflict are enforced, a site is in one group only, members share the cookieless id
// on the same day (and not across days), user ids join across members, a site outside the group keeps its own ids,
// and the journeys report sees one person moving from the blog to the shop and converting there.
func TestSiteGroupsEndToEnd(t *testing.T) {
	s := startStack(t)
	anon := cred{}
	tok, err := s.svc.SetupToken(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := s.must(http.StatusCreated, s.do(anon, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": tok, "email": "admin@g.example",
		"password": pw, "name": "Ada", "org_name": "Org G", "site_name": "Blog", "domain": "blog.g.example", "timezone": "UTC"}))
	blog := uint32(r.num("site_id"))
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

	all := map[string]any{"cookieless": true, "consented": true, "user_ids": true}
	group := func(ids []uint32, confirmed bool) resp {
		return s.do(a, http.MethodPost, "/api/v1/site-groups", map[string]any{"name": fmt.Sprint("G", ids), "site_ids": ids, "sharing": all, "controller_confirmed": confirmed})
	}
	if r := group([]uint32{blog, shop}, false); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.raw, "controller") {
		t.Errorf("without confirmation = %d %s, want 422", r.code, r.raw)
	}
	if r := group([]uint32{blog, strict}, true); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.raw, "CNIL") {
		t.Errorf("CNIL member = %d %s, want 422 naming the preset", r.code, r.raw)
	}
	g := s.must(http.StatusCreated, group([]uint32{blog, shop}, true))
	gid := g.num("id")
	if g.body["controller_confirmed_by"] == nil || len(g.body["hosts"].([]any)) != 2 {
		t.Errorf("group = %s", g.raw)
	}
	s.must(http.StatusConflict, group([]uint32{shop, other}, true)) // a site is in at most one group
	s.must(http.StatusUnprocessableEntity, s.do(a, http.MethodPatch, fmt.Sprintf("/api/v1/site-groups/%d", gid),
		map[string]any{"site_ids": []uint32{blog, shop, other}})) // adding a site needs the confirmation again
	evs := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/orgs/"+fmt.Sprint(g.body["org_id"])+"/audit-events?limit=50", nil)).raw
	if !strings.Contains(evs, "site_group.created") {
		t.Error("group creation is not audited")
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
	const ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	vid := func(site uint32, host string) uint64 {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/event",
			strings.NewReader(fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://%s/"}`, site, host)))
		req.RemoteAddr, req.Header["User-Agent"] = "203.0.113.9:4000", []string{ua}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("collector = %d %s", rec.Code, rec.Body)
		}
		return pub.evs[len(pub.evs)-1].VisitorID
	}
	day1Blog, day1Shop, day1Other := vid(blog, "blog.g.example"), vid(shop, "shop.g.example"), vid(other, "other.g.example")
	if day1Blog != day1Shop {
		t.Error("members must share the cookieless id on the same day")
	}
	if day1Other == day1Blog {
		t.Error("a site outside the group must keep its own id")
	}
	now = now.Add(24 * time.Hour)
	if vid(shop, "shop.g.example") == day1Blog {
		t.Error("the shared id must not join across days")
	}

	// The running server: one browser reads the blog, then buys in the shop; a consented user id on both members
	// and on the outside site.
	send := func(site uint32, host, extra string) {
		t.Helper()
		body := fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://%s/"%s}`, site, host, extra)
		if strings.Contains(extra, `"type"`) {
			body = fmt.Sprintf(`{"site":%d,"url":"https://%s/"%s}`, site, host, extra)
		}
		req, _ := http.NewRequestWithContext(s.ctx, http.MethodPost, s.base+"/api/event", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("User-Agent", ua)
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
	send(blog, "blog.g.example", "")
	send(shop, "shop.g.example", "")
	send(shop, "shop.g.example", `,"type":"event","name":"purchase"`)
	send(other, "other.g.example", "")
	send(blog, "blog.g.example", `,"consent":true,"vid":"00000000000000a1","uid":"alice"`)
	send(shop, "shop.g.example", `,"consent":true,"vid":"00000000000000b2","uid":"alice"`)
	send(other, "other.g.example", `,"consent":true,"vid":"00000000000000c3","uid":"alice"`)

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
		t.Errorf("users across the group = %v, want 1 (user ids hashed per group)", n)
	}
	if n := figure([]uint32{blog, other}, "users"); n != 2 {
		t.Errorf("users blog + outside site = %v, want 2 (outside keeps its per-site hash)", n)
	}

	j := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/site-groups/%d/journeys?from=%s&to=%s", gid, today, today), nil))
	// Cookieless browser + two consented ids (a1 on the blog, b2 in the shop, not linked by a link click).
	if j.num("people") != 3 || j.num("site_visitors") != 4 || j.num("multi_site") != 1 || j.body["estimated"] != true {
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
	f := s.must(http.StatusOK, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/site-groups/%d/funnel", gid), map[string]any{"from": today, "to": today,
		"steps": []map[string]any{{"site_id": blog}, {"site_id": shop, "goal_id": goal}}}))
	if steps := f.body["steps"].([]any); steps[1].(map[string]any)["people"].(float64) != 1 {
		t.Errorf("cross-site funnel = %s", f.raw)
	}

	s.must(http.StatusNoContent, s.do(a, http.MethodDelete, fmt.Sprintf("/api/v1/site-groups/%d", gid), nil))
	s.must(http.StatusNotFound, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/site-groups/%d", gid), nil))
}

// TestGroupFunnelsEndToEnd covers saved cross-site funnels on real Postgres and ClickHouse: CRUD with its
// validation (member sites, a goal of the step's site, unique names), permissions (stats:read on every member to
// view, funnels:write on every member to edit, partial access 403, another org 404), runs with a comparison period
// and the list headlines, and the cascade when the group is deleted.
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
	gid := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/site-groups", map[string]any{"name": "Acme", "site_ids": []uint32{blog, shop},
		"sharing": map[string]any{"cookieless": true, "consented": false, "user_ids": false}, "controller_confirmed": true})).num("id")
	base := fmt.Sprintf("/api/v1/site-groups/%d/funnels", gid)

	// Create and its validation.
	steps := []map[string]any{{"site_id": blog, "path": "/blog/", "label": "Read article"}, {"site_id": shop, "goal_id": goal}}
	f := s.must(http.StatusCreated, s.do(a, http.MethodPost, base, map[string]any{"name": "Blog to purchase", "steps": steps}))
	fid := f.num("id")
	if f.num("window_days") != 7 || f.num("group_id") != gid {
		t.Errorf("created = %s", f.raw)
	}
	s.must(http.StatusConflict, s.do(a, http.MethodPost, base, map[string]any{"name": "Blog to purchase", "steps": steps}))
	for name, bad := range map[string][]map[string]any{
		"site outside the group": {{"site_id": blog}, {"site_id": other}},
		"goal of another site":   {{"site_id": blog}, {"site_id": shop, "goal_id": blogGoal}},
	} {
		if r := s.do(a, http.MethodPost, base, map[string]any{"name": name, "steps": bad}); r.code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, r.code, r.raw)
		}
	}
	s.must(http.StatusUnprocessableEntity, s.do(a, http.MethodPatch, fmt.Sprintf("%s/%d", base, fid), map[string]any{"window_days": 31}))
	p := s.must(http.StatusOK, s.do(a, http.MethodPatch, fmt.Sprintf("%s/%d", base, fid), map[string]any{"window_days": 14}))
	if p.str("name") != "Blog to purchase" || p.num("window_days") != 14 || len(p.body["steps"].([]any)) != 2 {
		t.Errorf("patched = %s", p.raw)
	}
	second := s.must(http.StatusCreated, s.do(a, http.MethodPost, base, map[string]any{"name": "Any shop visit",
		"steps": []map[string]any{{"site_id": blog}, {"site_id": shop}}, "window_days": 1})).num("id")
	if l := s.must(http.StatusOK, s.do(a, http.MethodGet, base, nil)).body["funnels"].([]any); len(l) != 2 ||
		l[0].(map[string]any)["name"] != "Any shop visit" {
		t.Errorf("list = %v", l)
	}

	// One browser reads the blog, then buys in the shop (cookieless ids shared on the same day).
	const ua = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	send := func(body string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(s.ctx, http.MethodPost, s.base+"/api/event", strings.NewReader(body))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("User-Agent", ua)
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
	send(fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://blog.f.example/blog/hello"}`, blog))
	send(fmt.Sprintf(`{"site":%d,"type":"pageview","url":"https://shop.f.example/"}`, shop))
	send(fmt.Sprintf(`{"site":%d,"type":"event","name":"purchase","url":"https://shop.f.example/"}`, shop))
	today := time.Now().UTC().Format("2006-01-02")
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
	people := func(r resp, key string) []float64 {
		var out []float64
		src := r.body
		if key != "" {
			src, _ = r.body[key].(map[string]any)
		}
		list, _ := src["steps"].([]any)
		for _, x := range list {
			out = append(out, x.(map[string]any)["people"].(float64))
		}
		return out
	}
	var run resp
	eventually(t, 30*time.Second, func() error {
		run = s.do(a, http.MethodPost, fmt.Sprintf("%s/%d/run", base, fid), map[string]any{"from": today, "to": today, "timezone": "UTC",
			"compare": map[string]any{"from": yesterday, "to": yesterday}})
		if got := people(run, ""); run.code != http.StatusOK || len(got) != 2 || got[1] != 1 {
			return fmt.Errorf("run = %d %s", run.code, run.raw)
		}
		return nil
	})
	if prev := people(run, "previous"); len(prev) != 2 || prev[0] != 0 {
		t.Errorf("previous = %v (%s)", prev, run.raw)
	}
	heads := s.must(http.StatusOK, s.do(a, http.MethodPost, base+"/run", map[string]any{"from": today, "to": today,
		"ids": []int64{second, 999999, fid}})).body["funnels"].([]any)
	if len(heads) != 2 || heads[0].(map[string]any)["id"].(float64) != float64(second) ||
		heads[1].(map[string]any)["completed"].(float64) != 1 || heads[1].(map[string]any)["conversion"].(float64) != 1 {
		t.Errorf("headlines = %v", heads)
	}
	s.must(http.StatusBadRequest, s.do(a, http.MethodPost, fmt.Sprintf("%s/%d/run", base, fid), map[string]any{"from": "2026-01-01", "to": "2026-12-31"}))

	// Permissions: viewers read; partial read access is 403; editing needs funnels:write on every member.
	s.member("viewer@f.example", org, authz.RoleViewer)
	v := cred{cookie: s.login("viewer@f.example")}
	s.must(http.StatusOK, s.do(v, http.MethodGet, fmt.Sprintf("%s/%d", base, fid), nil))
	s.must(http.StatusForbidden, s.do(v, http.MethodPost, base, map[string]any{"name": "V", "steps": steps}))
	u := s.member("some@f.example", org, authz.RoleMember)
	grant := func(site uint32, role authz.SiteRole) {
		if err := s.svc.SetSiteGrant(s.ctx, authz.Principal{Kind: authz.KindSystem}, org, site, u.ID, authz.SiteGrant{OrgID: org, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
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
	s.must(http.StatusNoContent, s.do(a, http.MethodDelete, fmt.Sprintf("/api/v1/site-groups/%d", gid), nil))
	var left int
	if err := s.db.Pool.QueryRow(s.ctx, "SELECT count(*) FROM group_funnels").Scan(&left); err != nil || left != 0 {
		t.Errorf("group funnels after the group's deletion = %d, %v", left, err)
	}
}
