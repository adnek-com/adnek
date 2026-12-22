//go:build integration

package semantic_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

type orgSites []sites.Site

func (o orgSites) OrgSites(orgID uint32) []sites.Site {
	var out []sites.Site
	for _, s := range o {
		if s.OrgID == orgID {
			out = append(out, s)
		}
	}
	return out
}

// AllSites lets the list serve as the rollup's site zones too (rollup_integration_test.go).
func (o orgSites) AllSites() []sites.Site { return o }

// TestIntegrationSiteNetwork: a blog (site 1) and a shop (site 2) of one org link to each other; site 3 of the same org
// is not readable (not in the network query) and site 9 belongs to another org. Checks the own_websites channel (stored as the 0.0.x website and as other_websites; old filter values still match), the
// internal referrer of a site's second host, the network edges with conversions and outlinks, and that the
// unreadable site only appears as site 0.
func TestIntegrationSiteNetwork(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := clickhouse.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	day := time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC)
	var events []event.Event
	n := uint64(0)
	add := func(org, site uint32, ref, channel string, steps ...event.Event) {
		n++
		for i, e := range steps {
			e.OrgID, e.SiteID, e.SessionID, e.VisitorID, e.EventID = org, site, n, n, uuid.New()
			e.Timestamp, e.ReferrerHost, e.Channel, e.EntryPath = day.Add(time.Duration(n)*time.Minute+time.Duration(i)*time.Second), ref, channel, "/"
			if e.Path == "" {
				e.Path = "/"
			}
			events = append(events, e)
		}
	}
	pv := func(path string) event.Event { return event.Event{Type: event.TypePageview, Path: path} }
	ol := func(u string) event.Event { return event.Event{Type: event.TypeOutlink, Name: u} }
	// Blog: two visits from the shop (one a subdomain host of the shop), one from search, one from site 3, one that
	// enters from its own second host (blog.example.net, an allowed host), each with outlinks to the shop.
	add(1, 1, "shop.example.com", "website", pv("/"), ol("https://www.shop.example.com/p/1"))
	add(1, 1, "help.shop.example.com", "website", pv("/"))
	add(1, 1, "google.com", "search", pv("/"), ol("https://shop.example.com/"), ol("https://example.org/x"))
	add(1, 1, "secret.example.io", "website", pv("/"), ol("https://secret.example.io/"))
	add(1, 1, "blog.example.net", "website", pv("/"))
	// Shop: three visits from the blog, two of them convert (goal: /thanks); one from another org's site.
	add(1, 2, "blog.example.org", "website", pv("/"), pv("/thanks"))
	add(1, 2, "blog.example.org", "website", pv("/thanks"))
	add(1, 2, "blog.example.org", "website", pv("/"))
	add(1, 2, "other.example", "other_websites", pv("/"))
	add(2, 9, "blog.example.org", "website", pv("/")) // another org: never in org 1's network
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	list := orgSites{
		{ID: 1, OrgID: 1, Domain: "blog.example.org", Privacy: &sites.Privacy{AllowedHosts: []string{"blog.example.net", "localhost"}}},
		{ID: 2, OrgID: 1, Domain: "www.shop.example.com"},
		{ID: 3, OrgID: 1, Domain: "secret.example.io"},
		{ID: 9, OrgID: 2, Domain: "other.example"},
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	eng.UseNetwork(list)
	goals := goalList{{ID: 1, OrgID: 1, SiteID: 2, Name: "Thanks", MatchType: "path_equals", MatchValue: "/thanks"}}
	eng.UseGoals(&goals, time.Minute)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1, 2}}

	// Channels (query time): shop → blog is own_websites, the blog's own second host is direct, other.example stays a
	// referral because it belongs to another org.
	res, err := eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1, 2}, From: "2026-03-10", To: "2026-03-10",
		Metrics: []string{"visits"}, Dimensions: []string{"site", "channel"}, Sort: []semantic.Sort{{Field: "site"}, {Field: "channel"}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range res.Rows {
		got[r[0].(string)+" "+r[1].(string)] = toInt(r[2])
	}
	want := map[string]int64{"1 own_websites": 3, "1 search": 1, "1 direct": 1, "2 own_websites": 3, "2 other_websites": 1}
	if len(got) != len(want) {
		t.Errorf("channels = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("channels[%s] = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
	// A filter on the new channel works too.
	res, err = eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{2}, From: "2026-03-10", To: "2026-03-10", Metrics: []string{"visits"},
		Filters: []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"own_network"}}}}) // the 0.0.x id, rewritten
	if err != nil || toInt(res.Rows[0][0]) != 3 {
		t.Fatalf("own_network filter: %v %v", res, err)
	}

	// Funnels, transitions and the visits log read the same network-aware channel (breakdown, filters, entrances, rows).
	thanks := sites.FunnelDefinition{Steps: []sites.FunnelStep{{Type: "path_equals", Value: "/"}, {Type: "path_equals", Value: "/thanks"}}}
	fr, err := eng.Funnel(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{2}}, thanks, semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10", Breakdown: "channel"})
	if err != nil {
		t.Fatal(err)
	}
	byChannel := map[string][]uint64{}
	for _, r := range fr.Breakdown {
		byChannel[r.Value] = r.Counts
	}
	if c := byChannel["own_websites"]; len(byChannel) != 2 || len(c) != 2 || c[0] != 2 || c[1] != 1 || byChannel["other_websites"][0] != 1 {
		t.Errorf("funnel by channel = %v", byChannel)
	}
	fr, err = eng.Funnel(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{2}}, thanks, semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10",
		Filters: []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"own_websites"}}}})
	if err != nil || fr.Steps[0].Count != 2 || fr.Steps[1].Count != 1 {
		t.Errorf("funnel own_network filter = %+v, %v", fr, err)
	}
	tr, err := eng.Transitions(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}, VisitorLevel: true}, semantic.TransitionsQuery{Page: "/", From: "2026-03-10", To: "2026-03-10", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	entrances := map[string]uint64{}
	for _, g := range tr.Previous {
		if g.Kind == "entrance" {
			entrances[g.Channel] = g.Count
		}
	}
	if len(entrances) != 3 || entrances["own_websites"] != 3 || entrances["direct"] != 1 || entrances["search"] != 1 {
		t.Errorf("transitions entrances = %v", entrances)
	}
	vl, err := semantic.NewVisitLog(eng, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	vs, err := vl.Visits(ctx, 1, 2, semantic.VisitsQuery{From: "2026-03-10", To: "2026-03-10", Timezone: "UTC",
		Filters: []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"own_network"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs.Visits) != 3 || vs.Visits[0].Channel != "own_websites" {
		t.Errorf("visits log own_network = %+v", vs.Visits)
	}

	// The network of sites 1 and 2 (site 3 is not readable: aggregated as site 0).
	q := semantic.NetworkQuery{SiteIDs: []uint32{1, 2}, From: "2026-03-10", To: "2026-03-10", Timezone: "UTC"}
	qs := semantic.NetworkQueries(q)
	visits, err := eng.Run(ctx, scope, qs[0])
	if err != nil {
		t.Fatal(err)
	}
	outlinks, err := eng.Run(ctx, scope, qs[1])
	if err != nil {
		t.Fatal(err)
	}
	net := semantic.BuildNetwork(q, visits, outlinks)
	nodes := map[uint32]semantic.NetworkNode{}
	for _, nd := range net.Nodes {
		nodes[nd.SiteID] = nd
	}
	if len(nodes) != 3 || nodes[1].Visits != 5 || nodes[2].Visits != 4 || nodes[2].Conversions != 2 {
		t.Errorf("nodes = %+v", net.Nodes)
	}
	edges := map[[2]uint32]semantic.NetworkEdge{}
	for _, e := range net.Edges {
		edges[[2]uint32{e.From, e.To}] = e
	}
	if e := edges[[2]uint32{1, 2}]; e.Visits != 3 || e.Conversions != 2 || e.Outlinks != 2 || e.ClickRate == nil || *e.ClickRate != 60 {
		t.Errorf("blog → shop = %+v", e)
	}
	if e := edges[[2]uint32{2, 1}]; e.Visits != 2 || e.Outlinks != 0 {
		t.Errorf("shop → blog = %+v", e)
	}
	if e := edges[[2]uint32{0, 1}]; e.Visits != 1 || e.ClickRate != nil {
		t.Errorf("other sites → blog = %+v", e)
	}
	if e := edges[[2]uint32{1, 0}]; e.Outlinks != 1 {
		t.Errorf("blog → other sites = %+v", e)
	}
	if len(edges) != 4 {
		t.Errorf("edges = %+v", net.Edges)
	}
	// The internal dimensions are not part of the public query language.
	if _, err := eng.Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-10", To: "2026-03-10",
		Metrics: []string{"visits"}, Dimensions: []string{"network_source"}}); err == nil {
		t.Error("network_source accepted in a public query")
	}
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case uint64:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	}
	return -1
}
