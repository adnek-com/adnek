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
