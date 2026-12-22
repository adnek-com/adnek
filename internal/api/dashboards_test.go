package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeDashboards is an in-memory DashboardStore with the store's scoping and visibility rules.
type fakeDashboards struct {
	list   []sites.Dashboard
	shares []sites.DashboardShare
	next   int64
}

func (f *fakeDashboards) ListDashboards(_ context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Dashboard, error) {
	out := []sites.Dashboard{}
	for _, d := range f.list {
		if d.OrgID == orgID && (d.SiteID == nil || *d.SiteID == siteID) && (d.Visibility == sites.SegmentOrg || d.OwnedBy(o)) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDashboards) GetDashboard(_ context.Context, _ uint32, id int64) (sites.Dashboard, error) {
	if i := slices.IndexFunc(f.list, func(d sites.Dashboard) bool { return d.ID == id }); i >= 0 {
		return f.list[i], nil
	}
	return sites.Dashboard{}, sites.ErrDashboardNotFound
}

func (f *fakeDashboards) CreateDashboard(_ context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	if err := d.Validate(); err != nil {
		return d, err
	}
	f.next++
	d.ID = f.next
	f.list = append(f.list, d)
	return d, nil
}

func (f *fakeDashboards) UpdateDashboard(_ context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	if err := d.Validate(); err != nil {
		return d, err
	}
	i := slices.IndexFunc(f.list, func(x sites.Dashboard) bool { return x.ID == d.ID && x.OrgID == d.OrgID })
	if i < 0 {
		return d, sites.ErrDashboardNotFound
	}
	f.list[i] = d
	return d, nil
}

func (f *fakeDashboards) DeleteDashboard(_ context.Context, orgID uint32, id int64) error {
	i := slices.IndexFunc(f.list, func(x sites.Dashboard) bool { return x.ID == id && x.OrgID == orgID })
	if i < 0 {
		return sites.ErrDashboardNotFound
	}
	f.list = slices.Delete(f.list, i, i+1)
	return nil
}

func (f *fakeDashboards) ListDashboardShares(_ context.Context, orgID uint32, dashboardID int64) ([]sites.DashboardShare, error) {
	out := []sites.DashboardShare{}
	for _, s := range f.shares {
		if s.OrgID == orgID && s.DashboardID == dashboardID && s.RevokedAt == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeDashboards) CreateDashboardShare(_ context.Context, s sites.DashboardShare) (sites.DashboardShare, error) {
	if err := s.Validate(); err != nil {
		return s, err
	}
	f.next++
	s.ID = f.next
	f.shares = append(f.shares, s)
	return s, nil
}

func (f *fakeDashboards) RevokeDashboardShare(_ context.Context, orgID uint32, dashboardID, id int64) (sites.DashboardShare, error) {
	for i, s := range f.shares {
		if s.OrgID == orgID && s.DashboardID == dashboardID && s.ID == id && s.RevokedAt == nil {
			now := time.Now()
			f.shares[i].RevokedAt = &now
			return f.shares[i], nil
		}
	}
	return sites.DashboardShare{}, sites.ErrDashboardNotFound
}

func (f *fakeDashboards) DashboardShareByToken(ctx context.Context, hash string) (sites.DashboardShare, sites.Dashboard, error) {
	for _, s := range f.shares {
		if s.TokenHash == hash && s.Active(time.Now()) {
			d, err := f.GetDashboard(ctx, s.OrgID, s.DashboardID)
			return s, d, err
		}
	}
	return sites.DashboardShare{}, sites.Dashboard{}, sites.ErrDashboardNotFound
}

// countEngine answers every query with one row of 7s per metric and counts the queries.
type countEngine struct {
	n      atomic.Int32
	scopes []semantic.Scope
	last   semantic.Query
}

func (e *countEngine) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.n.Add(1)
	e.scopes, e.last = append(e.scopes, s), q
	r := &semantic.Result{}
	row := []any{}
	for _, m := range q.Metrics {
		r.Columns = append(r.Columns, semantic.Column{ID: m, Kind: "metric", Type: "number"})
		row = append(row, 7)
	}
	r.Rows = [][]any{row}
	return r, nil
}

func TestDashboards(t *testing.T) {
	store, eng := &fakeDashboards{}, &countEngine{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test",
		Dashboards: store, Engine: eng, BaseURL: "https://adnek.example"}))
	kpi := map[string]any{"id": "k1", "type": "kpi", "x": 0, "y": 0, "w": 12, "h": 2, "metrics": []string{"visitors", "visits"}}
	create := func(tok string, body map[string]any) (int, Dashboard) {
		t.Helper()
		resp := api.Post("/api/v1/dashboards", bearer(tok), body)
		var d Dashboard
		_ = json.Unmarshal(resp.Body.Bytes(), &d)
		return resp.Code, d
	}
	dash := func(name, vis string, widgets ...map[string]any) map[string]any {
		return map[string]any{"site_id": 1, "name": name, "visibility": vis, "widgets": widgets}
	}

	// Viewers may keep private dashboards; shared ones need dashboards:write.
	code, mine := create("vic", dash(" Mine ", "private", kpi))
	if code != http.StatusCreated || mine.Name != "Mine" || !mine.Mine || !mine.Editable || len(mine.Widgets) != 1 {
		t.Fatalf("viewer private = %d %+v", code, mine)
	}
	if code, _ := create("vic", dash("Team", "org")); code != http.StatusForbidden {
		t.Errorf("viewer shared = %d, want 403", code)
	}
	code, team := create("ana", dash("Team", "org", kpi))
	if code != http.StatusCreated || !team.Editable {
		t.Fatalf("analyst shared = %d %+v", code, team)
	}
	if code, _ := create("eve", dash("Steal", "private")); code != http.StatusNotFound {
		t.Errorf("other org = %d, want 404", code)
	}
	bad := []map[string]any{
		{"id": "x", "type": "kpi", "x": 0, "y": 0, "w": 12, "h": 2, "metrics": []string{"nope"}},
		{"id": "x", "type": "breakdown", "x": 0, "y": 0, "w": 6, "h": 6, "metrics": []string{"visitors"}, "dimension": "nope"},
		{"id": "x", "type": "kpi", "x": 8, "y": 0, "w": 6, "h": 2, "metrics": []string{"visitors"}},
		{"id": "x", "type": "timeseries", "x": 0, "y": 0, "w": 6, "h": 2},
	}
	for _, w := range bad {
		if code, _ := create("vic", dash("Bad", "private", w)); code != http.StatusUnprocessableEntity {
			t.Errorf("widget %v = %d, want 422", w, code)
		}
	}
	if code, d := create("vic", dash("Goals", "private", map[string]any{"id": "g", "type": "kpi", "x": 0, "y": 0, "w": 4, "h": 2,
		"metrics": []string{"goal:12:conversions"}})); code != http.StatusCreated || d.Widgets[0].Metrics[0] != "goal:12:conversions" {
		t.Errorf("goal metric = %d", code)
	}

	// Listing and reading respect visibility; another user's private dashboard is a 404.
	var list DashboardsOutput
	_ = json.Unmarshal(api.Get("/api/v1/dashboards?site_id=1", bearer("ana")).Body.Bytes(), &list.Body)
	if len(list.Body.Dashboards) != 1 || list.Body.Dashboards[0].ID != team.ID {
		t.Errorf("ana's list = %+v", list.Body.Dashboards)
	}
	for tok, want := range map[string]int{"vic": 200, "ana": 404, "eve": 404} {
		if r := api.Get(fmt.Sprintf("/api/v1/dashboards/%d", mine.ID), bearer(tok)); r.Code != want {
			t.Errorf("get mine as %s = %d, want %d", tok, r.Code, want)
		}
	}
	if r := api.Get(fmt.Sprintf("/api/v1/dashboards/%d", team.ID), bearer("vic")); r.Code != 200 || strings.Contains(r.Body.String(), `"editable":true`) {
		t.Errorf("viewer reads shared = %d %s", r.Code, r.Body)
	}

	// Writes.
	if r := api.Patch(fmt.Sprintf("/api/v1/dashboards/%d", team.ID), bearer("vic"), map[string]any{"name": "x"}); r.Code != http.StatusForbidden {
		t.Errorf("viewer edits shared = %d", r.Code)
	}
	moved := map[string]any{"id": "k1", "type": "kpi", "x": 0, "y": 3, "w": 6, "h": 2, "metrics": []string{"visitors"}}
	if r := api.Patch(fmt.Sprintf("/api/v1/dashboards/%d", team.ID), bearer("ana"), map[string]any{"widgets": []any{moved}}); r.Code != 200 ||
		store.list[1].Widgets[0].Y != 3 {
		t.Errorf("analyst moves widget = %d %s", r.Code, r.Body)
	}
	r := api.Post(fmt.Sprintf("/api/v1/dashboards/%d/duplicate", team.ID), bearer("vic"))
	var cp Dashboard
	_ = json.Unmarshal(r.Body.Bytes(), &cp)
	if r.Code != http.StatusCreated || cp.Name != "Copy of Team" || cp.Visibility != "private" || !cp.Mine || len(cp.Widgets) != 1 {
		t.Errorf("duplicate = %d %+v", r.Code, cp)
	}
	if r := api.Delete(fmt.Sprintf("/api/v1/dashboards/%d", team.ID), bearer("vic")); r.Code != http.StatusForbidden {
		t.Errorf("viewer deletes shared = %d", r.Code)
	}
	if r := api.Delete(fmt.Sprintf("/api/v1/dashboards/%d", cp.ID), bearer("vic")); r.Code != http.StatusNoContent {
		t.Errorf("delete own copy = %d", r.Code)
	}

	// Widget data: one query per period, aggregate-only scope even for users with visits:read.
	eng.n.Store(0)
	r = api.Post("/api/v1/sites/1/widget-data", bearer("vic"), map[string]any{"from": "2026-01-01", "to": "2026-01-31",
		"compare_from": "2025-12-01", "compare_to": "2025-12-31", "widget": kpi})
	if r.Code != 200 || eng.n.Load() != 2 || !strings.Contains(r.Body.String(), `"previous"`) {
		t.Errorf("kpi widget = %d %s (queries %d)", r.Code, r.Body, eng.n.Load())
	}
	for _, s := range eng.scopes {
		if s.VisitorLevel {
			t.Error("widget ran with visitor-level scope")
		}
	}
	r = api.Post("/api/v1/sites/1/widget-data", bearer("vic"), map[string]any{"from": "2026-01-01", "to": "2026-01-31",
		"widget": map[string]any{"id": "m", "type": "map", "x": 0, "y": 0, "w": 6, "h": 6, "metrics": []string{"visitors"}, "geo": "DE"}})
	if r.Code != 200 || eng.last.Dimensions[0] != "region" || eng.last.Filters[0].Values[0] != "DE" {
		t.Errorf("map widget = %d, query %+v", r.Code, eng.last)
	}
	if r := api.Post("/api/v1/sites/2/widget-data", bearer("vic"), map[string]any{"from": "2026-01-01", "to": "2026-01-31", "widget": kpi}); r.Code != http.StatusNotFound {
		t.Errorf("widget on another org's site = %d", r.Code)
	}
}

func TestDashboardShares(t *testing.T) {
	store, eng := &fakeDashboards{}, &countEngine{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test",
		Dashboards: store, Engine: eng, BaseURL: "https://adnek.example/", IAM: creatorIAM(t, map[int64]authz.OrgRole{1: authz.RoleAnalyst})}))
	widgets := []sites.Widget{
		{ID: "k", Type: sites.WidgetKPI, W: 12, H: 2, Metrics: []string{"visitors"}},
		{ID: "t", Type: sites.WidgetText, Y: 2, W: 4, H: 2, Text: "Hello"},
	}
	d, _ := store.CreateDashboard(context.Background(), sites.Dashboard{OrgID: 1, SiteID: new(uint32(1)), Name: "Board", Widgets: widgets,
		Visibility: sites.SegmentOrg, Owner: sites.Owner{UserID: 1}})
	base := fmt.Sprintf("/api/v1/dashboards/%d/shares", d.ID)

	if r := api.Post(base, bearer("vic"), map[string]any{}); r.Code != http.StatusForbidden {
		t.Errorf("viewer creates a public link = %d, want 403", r.Code)
	}
	if r := api.Post(base, bearer("eve"), map[string]any{}); r.Code != http.StatusNotFound {
		t.Errorf("other org creates a public link = %d, want 404", r.Code)
	}
	if r := api.Post(base, bearer("ana"), map[string]any{"embed_origins": []string{"https://x.example; script-src *"}}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("CSP injection origin = %d", r.Code)
	}
	if r := api.Post(base, bearer("ana"), map[string]any{"filter": "nope==x"}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad filter = %d", r.Code)
	}
	r := api.Post(base, bearer("ana"), map[string]any{"compare": "off", "filter": "country==DE", "embed_origins": []string{"https://blog.example"}})
	var created ShareCreatedOutput
	_ = json.Unmarshal(r.Body.Bytes(), &created.Body)
	tok := created.Body.Token
	if r.Code != http.StatusCreated || !strings.HasPrefix(tok, "adkd_") || len(tok) != shareTokenLen ||
		created.Body.URL != "https://adnek.example/share/d/"+tok || created.Body.Share.Period != "30d" || created.Body.Share.ExpiresAt == nil {
		t.Fatalf("create share = %d %s", r.Code, r.Body)
	}
	if store.shares[0].TokenHash != iam.HashToken(tok) || strings.Contains(r.Body.String(), store.shares[0].TokenHash) {
		t.Error("token must be stored only as its hash, and the hash never returned")
	}
	if l := api.Get(base, bearer("ana")); l.Code != 200 || strings.Contains(l.Body.String(), tok) || !strings.Contains(l.Body.String(), `"hint"`) {
		t.Errorf("list shares = %d %s", l.Code, l.Body)
	}
	if l := api.Get(base, bearer("vic")); l.Code != 200 || strings.Contains(l.Body.String(), `"id"`) {
		t.Errorf("viewer lists shares = %d %s", l.Code, l.Body)
	}

	// The public endpoint: no credential, aggregate scope, frozen filter, 60 s cache.
	pub := "/api/v1/public/dashboards/" + tok
	eng.n.Store(0)
	r = api.Get(pub)
	var body PublicDashboard
	_ = json.Unmarshal(r.Body.Bytes(), &body)
	if r.Code != 200 || body.Name != "Board" || body.SiteName != "Site A" || len(body.Widgets) != 2 || body.Comparison != nil ||
		body.Data["k"].Current == nil || eng.n.Load() != 1 || r.Header().Get("Cache-Control") != "public, max-age=60" ||
		!strings.Contains(r.Header().Get("X-Robots-Tag"), "noindex") {
		t.Fatalf("public = %d %s (queries %d)", r.Code, r.Body, eng.n.Load())
	}
	if eng.scopes[len(eng.scopes)-1].VisitorLevel || eng.last.Filters[0].Dimension != "country" {
		t.Errorf("public query scope %+v, filters %+v", eng.scopes[len(eng.scopes)-1], eng.last.Filters)
	}
	if _, ok := body.Data["t"]; ok {
		t.Error("text widgets have no data")
	}
	api.Get(pub)
	if eng.n.Load() != 1 {
		t.Errorf("second public read ran %d queries, want the cached answer", eng.n.Load())
	}
	for _, bad := range []string{"nope", "adkd_" + strings.Repeat("A", 49), tok[:len(tok)-1] + "!"} {
		if r := api.Get("/api/v1/public/dashboards/" + bad); r.Code != http.StatusNotFound {
			t.Errorf("bad token %q = %d", bad, r.Code)
		}
	}

	// Revoking ends the link at once (cache dropped).
	if r := api.Delete(fmt.Sprintf("%s/%d", base, created.Body.Share.ID), bearer("vic")); r.Code != http.StatusForbidden {
		t.Errorf("viewer revokes = %d", r.Code)
	}
	if r := api.Delete(fmt.Sprintf("%s/%d", base, created.Body.Share.ID), bearer("ana")); r.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", r.Code, r.Body)
	}
	if r := api.Get(pub); r.Code != http.StatusNotFound {
		t.Errorf("revoked link = %d", r.Code)
	}
	if r := api.Delete(fmt.Sprintf("%s/%d", base, created.Body.Share.ID), bearer("ana")); r.Code != http.StatusNotFound {
		t.Errorf("revoke twice = %d", r.Code)
	}

	// Per-IP rate limit.
	limited := false
	for range publicPerIP + 1 {
		if api.Get("/api/v1/public/dashboards/nope").Code == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Error("public endpoint is not rate-limited")
	}
}

type lookupFunc func(string) (sites.DashboardShare, error)

func (f lookupFunc) DashboardShareByToken(_ context.Context, h string) (sites.DashboardShare, sites.Dashboard, error) {
	s, err := f(h)
	return s, sites.Dashboard{}, err
}

func TestShareFrame(t *testing.T) {
	tok := iam.NewToken(shareTokenPrefix)
	calls := 0
	lookup := lookupFunc(func(h string) (sites.DashboardShare, error) {
		calls++
		if h == iam.HashToken(tok) {
			return sites.DashboardShare{EmbedOrigins: []string{"https://blog.example", "https://*.example.org"}}, nil
		}
		return sites.DashboardShare{}, sites.ErrDashboardNotFound
	})
	mux := http.NewServeMux()
	mux.Handle("GET /share/d/{token}", ShareFrame(lookup, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {})))
	csp := "default-src 'self'; frame-ancestors 'none'; form-action 'self'"
	serve := func(path string) http.Header {
		w := httptest.NewRecorder()
		w.Header().Set("Content-Security-Policy", csp) // set by web.SecurityHeaders before the mux
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Header()
	}
	h := serve("/share/d/" + tok)
	if got := h.Get("Content-Security-Policy"); got != "default-src 'self'; frame-ancestors https://blog.example https://*.example.org; form-action 'self'" {
		t.Errorf("embeddable CSP = %q", got)
	}
	if h.Get("X-Robots-Tag") == "" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("headers = %v", h)
	}
	serve("/share/d/" + tok)
	if calls != 1 {
		t.Errorf("lookups = %d, want 1 (cached)", calls)
	}
	for _, p := range []string{"/share/d/" + iam.NewToken(shareTokenPrefix), "/share/d/garbage"} {
		if got := serve(p).Get("Content-Security-Policy"); got != csp {
			t.Errorf("%s: CSP = %q, want frame-ancestors 'none'", p, got)
		}
	}
}

// creators is the iam.Store of the users public links run as: user id → role in org 1 (absent: the account is gone).
type creators struct {
	iam.Store
	roles map[int64]authz.OrgRole
}

func (c creators) UserByID(_ context.Context, id int64) (iam.User, error) {
	if _, ok := c.roles[id]; !ok {
		return iam.User{}, iam.ErrNotFound
	}
	return iam.User{ID: id, Status: "active"}, nil
}

func (c creators) UserGrants(_ context.Context, id int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	return authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: c.roles[id]}}}, nil, nil
}

func creatorIAM(t *testing.T, roles map[int64]authz.OrgRole) *iam.Service {
	t.Helper()
	s, err := iam.New(creators{roles: roles}, iam.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// groupReports serves the groups of a ReportStore (the rest is unused here).
type groupReports struct {
	ReportStore
	g fakeGroups
}

func (r groupReports) GroupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error) {
	return r.g.GroupsByIDs(ctx, ids)
}

// TestDashboardShareRechecks: links need an org-wide dashboard, show a group's members, and stop when their
// creator may no longer publish (demoted, removed).
func TestDashboardShareRechecks(t *testing.T) {
	all := fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC"}, {ID: 3, OrgID: 1, Timezone: "UTC"}, {ID: 4, OrgID: 1, Kind: sites.KindGroup, Timezone: "UTC"}}}
	roles := map[int64]authz.OrgRole{1: authz.RoleAnalyst}
	store, eng := &fakeDashboards{}, &countEngine{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: all, Auth: segmentUsers(), Version: "test", Dashboards: store,
		Engine: eng, IAM: creatorIAM(t, roles), CustomReports: groupReports{g: fakeGroups{members: map[uint32][]uint32{4: {1, 3}}}}}))
	kpi := []sites.Widget{{ID: "k", Type: sites.WidgetKPI, W: 12, H: 2, Metrics: []string{"visitors"}}}
	dash := func(site uint32, vis string) string {
		d, _ := store.CreateDashboard(t.Context(), sites.Dashboard{OrgID: 1, SiteID: new(site), Name: "B", Widgets: kpi, Visibility: vis,
			Owner: sites.Owner{UserID: 1}})
		return fmt.Sprintf("/api/v1/dashboards/%d/shares", d.ID)
	}
	link := func(path string) string {
		t.Helper()
		r := api.Post(path, bearer("ana"), map[string]any{})
		var c ShareCreatedOutput
		_ = json.Unmarshal(r.Body.Bytes(), &c.Body)
		if r.Code != http.StatusCreated {
			t.Fatalf("create link = %d %s", r.Code, r.Body)
		}
		return "/api/v1/public/dashboards/" + c.Body.Token
	}

	if r := api.Post(dash(1, sites.SegmentPrivate), bearer("ana"), map[string]any{}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("link on a private dashboard = %d, want 422", r.Code)
	}
	group := link(dash(4, sites.SegmentOrg))
	if r := api.Get(group); r.Code != http.StatusOK || !slices.Equal(eng.scopes[len(eng.scopes)-1].SiteIDs, []uint32{1, 3}) {
		t.Errorf("group link = %d, scope %+v: want the group's members", r.Code, eng.scopes)
	}
	demoted, removed := link(dash(1, sites.SegmentOrg)), link(dash(1, sites.SegmentOrg))
	roles[1] = authz.RoleViewer // no shares:manage any more
	if r := api.Get(demoted); r.Code != http.StatusNotFound {
		t.Errorf("link of a demoted creator = %d, want 404", r.Code)
	}
	delete(roles, 1)
	if r := api.Get(removed); r.Code != http.StatusNotFound {
		t.Errorf("link of a removed creator = %d, want 404", r.Code)
	}
}

// An item whose site belongs to another org is a 404 even for a reader of that site (visibleOwned, shared by
// dashboards, segments, saved reports and annotations).
func TestOwnedItemOfForeignSite(t *testing.T) {
	store := &fakeDashboards{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test", Dashboards: store}))
	d, _ := store.CreateDashboard(t.Context(), sites.Dashboard{OrgID: 1, SiteID: new(uint32(2)), Name: "B", Visibility: sites.SegmentOrg,
		Owner: sites.Owner{UserID: 1}})
	if r := api.Get(fmt.Sprintf("/api/v1/dashboards/%d", d.ID), bearer("eve")); r.Code != http.StatusNotFound {
		t.Errorf("org 1 dashboard on org 2's site, read by org 2 = %d, want 404", r.Code)
	}
}
