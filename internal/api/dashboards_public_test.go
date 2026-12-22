package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// gateEngine holds every query until open is closed and counts the queries and the peak concurrency.
type gateEngine struct {
	open             chan struct{}
	n, running, peak atomic.Int32
}

func (e *gateEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.n.Add(1)
	r := e.running.Add(1)
	for p := e.peak.Load(); r > p && !e.peak.CompareAndSwap(p, r); p = e.peak.Load() {
	}
	<-e.open
	e.running.Add(-1)
	res := &semantic.Result{}
	for _, m := range q.Metrics {
		res.Columns = append(res.Columns, semantic.Column{ID: m, Kind: "metric", Type: "number"})
	}
	res.Rows = [][]any{make([]any, len(q.Metrics))}
	return res, nil
}

// publicFixture returns a dashboard store with n share links (one KPI widget each, no comparison) of org 1.
func publicFixture(t *testing.T, n int) (*fakeDashboards, []string) {
	store := &fakeDashboards{}
	var tokens []string
	for i := range n {
		d, err := store.CreateDashboard(context.Background(), sites.Dashboard{OrgID: 1, SiteID: new(uint32(1)), Name: "Board",
			Widgets:    []sites.Widget{{ID: "k", Type: sites.WidgetKPI, W: 12, H: 2, Metrics: []string{"visitors"}}},
			Visibility: sites.SegmentOrg, Owner: sites.Owner{UserID: 1}})
		if err != nil {
			t.Fatal(err)
		}
		tok := shareTokenPrefix + strings.Repeat(string(rune('a'+i)), shareTokenLen-len(shareTokenPrefix))
		store.shares = append(store.shares, sites.DashboardShare{ID: int64(100 + i), OrgID: 1, DashboardID: d.ID, SiteID: 1,
			TokenHash: iam.HashToken(tok), Period: "30d", Compare: "off", Owner: sites.Owner{UserID: 1}})
		tokens = append(tokens, tok)
	}
	return store, tokens
}

func getAll(api humatest.TestAPI, paths []string) []int {
	codes := make([]int, len(paths))
	var wg sync.WaitGroup
	for i, p := range paths {
		wg.Go(func() { codes[i] = api.Get(p).Code })
	}
	wg.Wait()
	return codes
}

// Concurrent requests for one link run its queries once and share the answer.
func TestPublicDashboardSingleFlight(t *testing.T) {
	store, tokens := publicFixture(t, 1)
	eng := &gateEngine{open: make(chan struct{})}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Version: "test", Dashboards: store, IAM: creatorIAM(t, map[int64]authz.OrgRole{1: authz.RoleAnalyst}),
		Engine: &countEngine{}, PublicEngine: eng}))
	paths := make([]string, 12)
	for i := range paths {
		paths[i] = "/api/v1/public/dashboards/" + tokens[0]
	}
	done := make(chan []int)
	go func() { done <- getAll(api, paths) }()
	for eng.n.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the other requests join the build in flight
	close(eng.open)
	for i, c := range <-done {
		if c != http.StatusOK {
			t.Errorf("request %d = %d", i, c)
		}
	}
	if n := eng.n.Load(); n != 1 {
		t.Errorf("%d queries for 12 concurrent requests of one link, want 1", n)
	}
}

// Share links run under their own per-org budget: however many links are loaded at once, members keep every slot
// of their limiter, and busy answers are reused for a few seconds instead of re-run per request.
func TestPublicDashboardOwnBudget(t *testing.T) {
	store, tokens := publicFixture(t, 4)
	eng := &gateEngine{open: make(chan struct{})}
	members := querylimit.New(4, 50*time.Millisecond)
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Version: "test", Dashboards: store, IAM: creatorIAM(t, map[int64]authz.OrgRole{1: authz.RoleAnalyst}),
		Engine: members.Runner(eng), PublicEngine: querylimit.New(PublicQueriesPerOrg, 50*time.Millisecond).Runner(eng)}))
	var paths []string
	for range 3 {
		for _, tok := range tokens {
			paths = append(paths, "/api/v1/public/dashboards/"+tok)
		}
	}
	done := make(chan []int)
	go func() { done <- getAll(api, paths) }()
	for eng.n.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond) // the other links' queries wait 50 ms for the public slot, then answer busy
	for i := range 4 {                 // members still get all four slots of org 1
		if _, err := members.Acquire(t.Context(), 1); err != nil {
			t.Fatalf("member slot %d while share links are loaded: %v", i+1, err)
		}
	}
	close(eng.open)
	<-done
	if p := eng.peak.Load(); p != 1 {
		t.Errorf("peak public queries %d, want %d", p, PublicQueriesPerOrg)
	}
	n := eng.n.Load()
	getAll(api, paths) // within the retry TTL: busy answers come from the cache too
	if eng.n.Load() != n {
		t.Errorf("repeat requests ran %d more queries, want 0 (incomplete answers cached for %s)", eng.n.Load()-n, publicRetryTTL)
	}
	busy := 0 // browsers and proxies keep an incomplete answer no longer than the server does
	for _, tok := range tokens {
		switch cc := api.Get("/api/v1/public/dashboards/" + tok).Header().Get("Cache-Control"); cc {
		case "public, max-age=10":
			busy++
		case "public, max-age=60":
		default:
			t.Errorf("Cache-Control = %q", cc)
		}
	}
	if busy == 0 {
		t.Error("no incomplete answer had max-age=10")
	}
}

// The public page gets catalog entries for exactly the widgets' metrics, so lower-is-better metrics read as such.
func TestWidgetMetrics(t *testing.T) {
	got := widgetMetrics(semantic.DefaultCatalog(), []sites.Widget{
		{Metrics: []string{"crashes", "goal:7:revenue"}}, {Metrics: []string{"crashes"}},
	})
	dir := map[string]string{}
	for _, m := range got {
		dir[m.ID] = m.GoodDirection
	}
	if len(got) != 2 || dir["crashes"] != semantic.GoodDown || dir["revenue"] != semantic.GoodUp {
		t.Errorf("widgetMetrics = %v", dir)
	}
}

// coverageEngine answers a daily visits query with visits on the first `days` days of the period.
type coverageEngine struct{ days int }

func (e coverageEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	res := &semantic.Result{}
	if q.Interval != "day" {
		res.Rows = [][]any{make([]any, len(q.Metrics))}
		return res, nil
	}
	from, _ := time.Parse(time.DateOnly, q.From)
	to, _ := time.Parse(time.DateOnly, q.To)
	for d, i := from, 0; !d.After(to); d, i = d.AddDate(0, 0, 1), i+1 {
		res.Rows = append(res.Rows, []any{d.Format(time.DateOnly), uint64(min(1, max(0, e.days-i)))})
	}
	return res, nil
}

// WEBB-5: the public page gets the previous period's coverage, so it hides deltas the app would hide.
func TestPublicDashboardCoverage(t *testing.T) {
	store, tokens := publicFixture(t, 1)
	store.shares[0].Compare = "previous"
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Version: "test", Dashboards: store,
		IAM: creatorIAM(t, map[int64]authz.OrgRole{1: authz.RoleAnalyst}), Engine: &countEngine{}, PublicEngine: coverageEngine{days: 3}}))
	r := api.Get("/api/v1/public/dashboards/" + tokens[0])
	var body PublicDashboard
	_ = json.Unmarshal(r.Body.Bytes(), &body)
	if r.Code != http.StatusOK || body.Comparison == nil || body.PreviousDaysWithData == nil || *body.PreviousDaysWithData != 3 {
		t.Fatalf("public = %d %s", r.Code, r.Body)
	}
}
