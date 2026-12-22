//go:build integration

package semantic_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationTransitions runs Transitions over hand-built visits and checks every count: previous pages,
// reloads, site searches, entrances by channel, next pages, outlinks, downloads, exits, the range boundary,
// org/site scoping, filters and item limits. It also checks the exit_page dimension.
func TestIntegrationTransitions(t *testing.T) {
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

	day := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	type visit struct {
		org, site            uint32
		id                   uint64
		start                time.Time
		channel, ref, campgn string
		steps                []string // "pv /path", "pv /path ?keyword" (site search), "ev name", "ol url", "dl url"
	}
	visits := []visit{
		{1, 1, 1, day.Add(9 * time.Hour), "search", "google.com", "", []string{"pv /", "pv /pricing", "ev signup", "pv /signup"}},
		{1, 1, 2, day.Add(10 * time.Hour), "", "", "", []string{"pv /pricing", "ol https://www.github.com/adnek", "pv /docs"}},
		{1, 1, 3, day.Add(11 * time.Hour), "social", "t.co", "", []string{"pv /pricing"}},
		{1, 1, 4, day.Add(12 * time.Hour), "search", "bing.com", "", []string{"pv /features", "pv /pricing", "pv /pricing", "dl https://x.example/a.pdf"}},
		{1, 1, 5, day.Add(13 * time.Hour), "campaign", "news.example", "spring", []string{"pv /search ?shoes", "pv /pricing", "pv /search ?plans"}},
		{1, 1, 6, day.Add(-2 * time.Minute), "ai_assistant", "chatgpt.com", "", []string{"pv /docs", "pv /pricing"}},     // starts the day before
		{1, 1, 7, day.Add(24*time.Hour - 10*time.Minute), "", "", "", []string{"pv /", "pv /x", "pv /y", "pv /pricing"}}, // focus after the range
		{2, 1, 8, day.Add(9 * time.Hour), "", "", "", []string{"pv /", "pv /pricing"}},                                   // other org
		{1, 2, 9, day.Add(9 * time.Hour), "", "", "", []string{"pv /", "pv /pricing"}},                                   // other site
	}
	var events []event.Event
	for _, v := range visits {
		entry, page := "", ""
		for i, s := range v.steps {
			e := event.Event{OrgID: v.org, SiteID: v.site, Timestamp: v.start.Add(time.Duration(i) * 4 * time.Minute), EventID: uuid.New(),
				SessionID: v.id, VisitorID: v.id, Channel: v.channel, ReferrerHost: v.ref, UTMCampaign: v.campgn, Country: "DE"}
			kind, arg := s[:2], s[3:]
			switch kind {
			case "pv":
				e.Type, e.Path = event.TypePageview, arg
				if p, kw, ok := strings.Cut(arg, " ?"); ok {
					e.Path, e.Props = p, map[string]string{"search": kw}
				}
			case "ev":
				e.Type, e.Name = event.TypeEvent, arg
			case "ol":
				e.Type, e.Name = event.TypeOutlink, arg
			case "dl":
				e.Type, e.Name = event.TypeDownload, arg
			}
			if e.Type == event.TypePageview {
				page = e.Path
			}
			e.Path = page // other actions happen on the current page
			if entry == "" {
				entry = e.Path
			}
			e.EntryPath = entry
			events = append(events, e)
		}
	}
	// Steps are 4 minutes apart: visit 6 crosses into the day, visit 7 out of it (its /pricing is on Mar 11).
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	run := func(q semantic.TransitionsQuery) *semantic.Transitions {
		t.Helper()
		q.Page, q.From, q.To = "/pricing", "2026-03-10", "2026-03-10"
		got, err := eng.Transitions(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}, VisitorLevel: true}, q)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	type g = semantic.TransitionGroup
	type it = semantic.TransitionItem
	items := func(kv ...any) []it {
		out := []it{}
		for i := 0; i < len(kv); i += 2 {
			out = append(out, it{Value: kv[i].(string), Count: uint64(kv[i+1].(int))})
		}
		return out
	}
	// strip drops shares (checked separately) to keep the tables readable.
	strip := func(gs []g) []g {
		for i := range gs {
			gs[i].Share = 0
			for j := range gs[i].Items {
				gs[i].Items[j].Share = 0
			}
		}
		return gs
	}

	all := run(semantic.TransitionsQuery{})
	if all.Pageviews != 7 {
		t.Fatalf("pageviews = %d, want 7: %+v", all.Pageviews, all)
	}
	if want := []g{
		{Kind: "page", Count: 4, Items: items("/", 1, "/docs", 1, "/features", 1, "/pricing", 1)},
		{Kind: "site_search", Count: 1, Items: items("shoes", 1)},
		{Kind: "entrance", Channel: "direct", Count: 1, Items: items(), Others: 1, OthersCount: 1},
		{Kind: "entrance", Channel: "social", Count: 1, Items: items("t.co", 1)},
	}; !reflect.DeepEqual(strip(all.Previous), want) {
		t.Errorf("previous =\n%+v\nwant\n%+v", all.Previous, want)
	}
	if s := all.Next[len(all.Next)-1].Share; s != 0.2857 {
		t.Errorf("exit share = %v, want 2/7 = 0.2857", s)
	}
	if want := []g{
		{Kind: "page", Count: 2, Items: items("/pricing", 1, "/signup", 1)},
		{Kind: "site_search", Count: 1, Items: items("plans", 1)},
		{Kind: "outlink", Count: 1, Items: items("github.com", 1)},
		{Kind: "download", Count: 1, Items: items("https://x.example/a.pdf", 1)},
		{Kind: "exit", Count: 2, Items: items(), Others: 2, OthersCount: 1},
	}; !reflect.DeepEqual(strip(all.Next), want) {
		t.Errorf("next =\n%+v\nwant\n%+v", all.Next, want)
	}

	// Visit-level filter: the search visits 1 and 4.
	search := run(semantic.TransitionsQuery{Filters: []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"search"}}}})
	if search.Pageviews != 3 || !reflect.DeepEqual(strip(search.Previous), []g{{Kind: "page", Count: 3, Items: items("/", 1, "/features", 1, "/pricing", 1)}}) {
		t.Errorf("channel=search: %+v", search)
	}
	// Event-level filters select visits and keep their whole sequence.
	for _, tc := range []struct {
		f    semantic.Filter
		want uint64
	}{
		{semantic.Filter{Dimension: "event_name", Op: "eq", Values: []string{"signup"}}, 1},  // visit 1
		{semantic.Filter{Dimension: "page", Op: "eq", Values: []string{"/features"}}, 2},     // visit 4 (both focus pageviews)
		{semantic.Filter{Dimension: "page", Op: "neq", Values: []string{"/features"}}, 5},    // all but visit 4
		{semantic.Filter{Dimension: "exit_page", Op: "eq", Values: []string{"/docs"}}, 1},    // visit 2
		{semantic.Filter{Dimension: "page", Op: "eq", Values: []string{"/nowhere"}}, 0},      // nothing
		{semantic.Filter{Dimension: "props.search", Op: "eq", Values: []string{"shoes"}}, 1}, // visit 5
	} {
		got := run(semantic.TransitionsQuery{Filters: []semantic.Filter{tc.f}})
		if got.Pageviews != tc.want {
			t.Errorf("%+v: pageviews = %d, want %d", tc.f, got.Pageviews, tc.want)
		}
		if tc.f.Dimension == "event_name" && !reflect.DeepEqual(strip(got.Next), []g{{Kind: "page", Count: 1, Items: items("/signup", 1)}}) {
			t.Errorf("event filter kept the event as a step: %+v", got.Next)
		}
	}
	// Item limit: the rest folds into others.
	one := run(semantic.TransitionsQuery{Limit: 1})
	if p := one.Previous[0]; len(p.Items) != 1 || p.Items[0].Value != "/" || p.Others != 3 || p.OthersCount != 3 {
		t.Errorf("limit 1: %+v", p)
	}

	// Exit pages: visits starting on the day by their last pageview (visit 6 started the day before).
	for name, e := range map[string]*semantic.Engine{"default": eng, "raw": semantic.NewEngine(db.Conn, semantic.DefaultCatalog().RawOnly(), time.Minute)} {
		res, err := e.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-10", To: "2026-03-10",
			Metrics: []string{"visits"}, Dimensions: []string{"exit_page"}, Sort: []semantic.Sort{{Field: "visits", Desc: true}, {Field: "exit_page"}}})
		if err != nil {
			t.Fatal(err)
		}
		want := [][]any{{"/pricing", uint64(3)}, {"/docs", uint64(1)}, {"/search", uint64(1)}, {"/signup", uint64(1)}}
		if !reflect.DeepEqual(res.Rows, want) {
			t.Errorf("%s: exit pages = %v, want %v", name, res.Rows, want)
		}
	}
	// As a filter of an event-mode report: pageviews by page of the visits that exited on /docs (visit 2).
	res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, semantic.Query{SiteIDs: []uint32{1}, From: "2026-03-10", To: "2026-03-10",
		Metrics: []string{"pageviews"}, Dimensions: []string{"page"}, Sort: []semantic.Sort{{Field: "page"}},
		Filters: []semantic.Filter{{Dimension: "exit_page", Op: "eq", Values: []string{"/docs"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]any{{"/docs", uint64(1)}, {"/pricing", uint64(1)}}; !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("exit_page filter: %v, want %v", res.Rows, want)
	}
}
