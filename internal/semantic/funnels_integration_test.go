//go:build integration

package semantic_test

import (
	"errors"
	"reflect"
	"strings"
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

// TestIntegrationFunnels runs funnels over hand-built visits that were stored before the funnels existed
// (retroactive) and checks exact counts: order, out-of-order steps, repeated steps, overlapping step conditions,
// strict order, window boundaries, visits across midnight, across-visits mode, goal and event steps, filters,
// breakdown, comparison and org/site scoping.
func TestIntegrationFunnels(t *testing.T) {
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
		org, site   uint32
		id, visitor uint64
		start       time.Time
		channel     string
		every       time.Duration // between actions
		steps       []string      // "pv /path" or "ev name"
	}
	h := func(n float64) time.Time { return day.Add(time.Duration(n * float64(time.Hour))) }
	m4 := 4 * time.Minute
	visits := []visit{
		{1, 1, 1, 1, h(9), "search", m4, []string{"pv /", "pv /pricing", "pv /signup"}},
		{1, 1, 2, 2, h(10), "", m4, []string{"pv /", "pv /pricing"}},
		{1, 1, 3, 3, h(11), "", m4, []string{"pv /pricing", "pv /", "pv /signup"}}, // out of order
		{1, 1, 4, 4, h(12), "search", m4, []string{"pv /", "pv /features", "pv /pricing", "ev x", "pv /signup"}},
		{1, 1, 5, 5, h(13), "social", m4, []string{"pv /pricing"}},
		{1, 1, 6, 6, h(14), "", m4, []string{"pv /"}},
		{1, 1, 7, 6, h(15), "", m4, []string{"pv /pricing"}},                                                            // visitor 6 returns
		{1, 1, 8, 8, h(16), "", m4, []string{"pv /", "pv /", "pv /pricing", "pv /pricing", "pv /signup"}},               // reloads
		{1, 1, 9, 9, h(17), "", 20 * time.Minute, []string{"pv /", "pv /pricing", "pv /signup"}},                        // slow
		{1, 1, 10, 10, h(24).Add(5 * time.Minute), "", m4, []string{"pv /", "pv /pricing", "pv /signup"}},               // next day
		{2, 1, 11, 11, h(9), "", m4, []string{"pv /", "pv /pricing", "pv /signup"}},                                     // other org
		{1, 2, 12, 12, h(9), "", m4, []string{"pv /", "pv /pricing", "pv /signup"}},                                     // other site
		{1, 1, 13, 13, h(24).Add(-4 * time.Minute), "", 3 * time.Minute, []string{"pv /", "pv /pricing", "pv /signup"}}, // across midnight
		{1, 1, 14, 14, h(18), "", m4, []string{"pv /", "pv /pricing", "pv /"}},
	}
	var events []event.Event
	for _, v := range visits {
		page := ""
		for i, s := range v.steps {
			e := event.Event{OrgID: v.org, SiteID: v.site, Timestamp: v.start.Add(time.Duration(i) * v.every), EventID: uuid.New(),
				SessionID: v.id, VisitorID: v.visitor, Channel: v.channel, Country: "DE", EntryPath: strings.TrimPrefix(v.steps[0], "pv ")}
			kind, arg := s[:2], s[3:]
			if kind == "pv" {
				e.Type, page = event.TypePageview, arg
			} else {
				e.Type, e.Name = event.TypeEvent, arg
			}
			e.Path = page
			events = append(events, e)
		}
	}
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	goals := goalList{{ID: 5, SiteID: 1, MatchType: sites.MatchPathStartsWith, MatchValue: "/sign"}}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	eng.UseGoals(&goals, time.Minute)
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	step := func(spec string) sites.FunnelStep {
		typ, v, _ := strings.Cut(spec, " ")
		return sites.FunnelStep{Type: typ, Value: v}
	}
	def := func(specs ...string) sites.FunnelDefinition {
		d := sites.FunnelDefinition{}
		for _, s := range specs {
			d.Steps = append(d.Steps, step(s))
		}
		return d
	}
	pages := def("path_equals /", "path_equals /pricing", "path_equals /signup")
	with := func(d sites.FunnelDefinition, f func(*sites.FunnelDefinition)) sites.FunnelDefinition {
		f(&d)
		return d
	}
	run := func(d sites.FunnelDefinition, q semantic.FunnelRun) *semantic.FunnelResult {
		t.Helper()
		if q.From == "" {
			q.From, q.To = "2026-03-10", "2026-03-10"
		}
		r, err := eng.Funnel(ctx, scope, 1, d, q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	counts := func(r *semantic.FunnelResult) []uint64 {
		out := []uint64{r.Total}
		for _, s := range r.Steps {
			out = append(out, s.Count)
		}
		return out
	}
	check := func(name string, r *semantic.FunnelResult, want ...uint64) {
		t.Helper()
		if got := counts(r); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: total+counts = %v, want %v", name, got, want)
		}
	}

	// Visits starting on Mar 10: 1-9, 13, 14 (10 starts on Mar 11; 11 and 12 belong to another org and site).
	all := run(pages, semantic.FunnelRun{})
	check("pages", all, 11, 9, 7, 5)
	if all.Unit != "visits" || all.Steps[0].Visitors != 9 || all.Steps[2].FromFirst != 0.5556 || all.Steps[1].DropOff != 2 || all.Steps[0].FromPrevious != 0.8182 {
		t.Errorf("pages figures = %+v", all)
	}
	check("strict", run(with(pages, func(d *sites.FunnelDefinition) { d.StrictOrder = true }), semantic.FunnelRun{}), 11, 9, 6, 3)
	check("window 30m", run(with(pages, func(d *sites.FunnelDefinition) { d.WindowSeconds = 1800 }), semantic.FunnelRun{}), 11, 9, 7, 4)
	check("window 480s", run(with(pages, func(d *sites.FunnelDefinition) { d.WindowSeconds = 480 }), semantic.FunnelRun{}), 11, 9, 6, 2)
	check("window 479s", run(with(pages, func(d *sites.FunnelDefinition) { d.WindowSeconds = 479 }), semantic.FunnelRun{}), 11, 9, 5, 1) // visit 4 reaches /pricing after exactly 480 s
	across := run(with(pages, func(d *sites.FunnelDefinition) { d.Mode, d.WindowSeconds = sites.FunnelAcrossVisits, 86400 }), semantic.FunnelRun{})
	check("across visits", across, 10, 9, 8, 4)
	if across.Unit != "visitors" {
		t.Errorf("across unit = %q", across.Unit)
	}
	check("repeated step", run(def("path_equals /", "path_equals /pricing", "path_equals /"), semantic.FunnelRun{}), 11, 9, 7, 1)
	check("overlapping steps", run(def("path_starts_with /", "path_equals /pricing"), semantic.FunnelRun{}), 11, 11, 7)
	check("goal step", run(def("path_equals /", "goal_id 5"), semantic.FunnelRun{}), 11, 9, 6)
	check("event step", run(def("event_name x", "path_equals /signup"), semantic.FunnelRun{}), 11, 1, 1)
	check("event step strict", run(with(def("path_equals /pricing", "event_name x", "path_equals /signup"),
		func(d *sites.FunnelDefinition) { d.StrictOrder = true }), semantic.FunnelRun{}), 11, 10, 1, 1)
	check("filter channel", run(pages, semantic.FunnelRun{Filters: []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"search"}}}}), 2, 2, 2, 2)
	check("filter no /features", run(pages, semantic.FunnelRun{Filters: []semantic.Filter{{Dimension: "page", Op: "neq", Values: []string{"/features"}}}}), 10, 8, 6, 4)
	check("next day", run(pages, semantic.FunnelRun{From: "2026-03-11", To: "2026-03-11"}), 1, 1, 1, 1)

	// Median times of the chain that reached each visit's furthest step. Step 1→2 over visits 1, 2, 4, 8, 9, 13, 14:
	// 4, 4, 8, 8 (visit 8's chain restarts on its second / and reaches /pricing 4 min later; its later /pricing
	// replaces the chain that then completes), 20, 3, 4 min → 4 min. Step 2→3 over 1, 4, 8, 9, 13: 4, 8, 4, 20, 3 →
	// 4 min. Completion: 8, 16, 12, 40, 6 → 12 min.
	secs := func(p *float64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	if got := []any{secs(all.Steps[0].MedianSecondsToNext), secs(all.Steps[1].MedianSecondsToNext), secs(all.Steps[2].MedianSecondsToNext),
		secs(all.MedianSecondsToComplete)}; !reflect.DeepEqual(got, []any{240.0, 240.0, nil, 720.0}) {
		t.Errorf("medians = %v", got)
	}
	// With a 30 minute window visit 9 no longer completes: 4 completions are below the minimum of 5.
	if w := run(with(pages, func(d *sites.FunnelDefinition) { d.WindowSeconds = 1800 }), semantic.FunnelRun{}); w.MedianSecondsToComplete != nil ||
		w.Steps[1].MedianSecondsToNext != nil || w.Steps[0].MedianSecondsToNext == nil {
		t.Errorf("window medians = %v %v %v", secs(w.Steps[0].MedianSecondsToNext), secs(w.Steps[1].MedianSecondsToNext), secs(w.MedianSecondsToComplete))
	}

	// The batch (funnel list) equals individual runs, in one query; a funnel with a deleted goal reports an error.
	batchDefs := []sites.FunnelDefinition{
		pages,
		with(pages, func(d *sites.FunnelDefinition) { d.StrictOrder = true }),
		with(pages, func(d *sites.FunnelDefinition) { d.WindowSeconds = 480 }),
		with(pages, func(d *sites.FunnelDefinition) { d.Mode, d.WindowSeconds = sites.FunnelAcrossVisits, 86400 }),
		def("path_equals /", "goal_id 5"),
		def("path_equals /", "path_equals /pricing", "path_equals /"),
		with(def("path_equals /pricing", "event_name x", "path_equals /signup"), func(d *sites.FunnelDefinition) { d.StrictOrder = true }),
		def("path_equals /", "goal_id 99"),
	}
	filters := []semantic.Filter{{Dimension: "page", Op: "neq", Values: []string{"/features"}}}
	heads, err := eng.FunnelBatch(ctx, scope, 1, batchDefs, semantic.FunnelBatchRun{From: "2026-03-10", To: "2026-03-10", Filters: filters})
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range batchDefs[:len(batchDefs)-1] {
		r := run(d, semantic.FunnelRun{Filters: filters})
		h := heads[i]
		if h.Error != "" || h.Total != r.Total || h.Entered != r.Steps[0].Count || h.Completed != r.Steps[len(r.Steps)-1].Count || h.Unit != r.Unit {
			t.Errorf("batch %d = %+v, run = %v", i, h, counts(r))
		}
	}
	if h := heads[len(heads)-1]; !strings.Contains(h.Error, "unknown goal 99") || h.Entered != 0 {
		t.Errorf("deleted goal in batch = %+v", h)
	}

	bd := run(pages, semantic.FunnelRun{Breakdown: "channel", Compare: &semantic.FunnelPeriod{From: "2026-03-09", To: "2026-03-09"}})
	check("breakdown totals", bd, 11, 9, 7, 5)
	want := []semantic.FunnelBreakdownRow{
		{Value: "", Total: 8, Counts: []uint64{7, 5, 3}},
		{Value: "search", Total: 2, Counts: []uint64{2, 2, 2}},
		{Value: "social", Total: 1, Counts: []uint64{0, 0, 0}},
	}
	if !reflect.DeepEqual(bd.Breakdown, want) {
		t.Errorf("breakdown = %+v", bd.Breakdown)
	}
	if bd.Previous == nil || bd.Previous.From != "2026-03-09" || bd.Previous.Total != 0 || bd.Previous.Steps[0].Count != 0 {
		t.Errorf("previous = %+v", bd.Previous)
	}

	// Errors: unknown goal, invalid definition, visitor-level (or, until the catalog has one, unknown) filter, foreign site.
	for name, f := range map[string]func() error{
		"unknown goal": func() error {
			_, err := eng.Funnel(ctx, scope, 1, def("path_equals /", "goal_id 99"), semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10"})
			return err
		},
		"one step": func() error {
			_, err := eng.Funnel(ctx, scope, 1, def("path_equals /"), semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10"})
			return err
		},
	} {
		if err := f(); !errors.Is(err, semantic.ErrInvalidQuery) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := eng.Funnel(ctx, scope, 1, pages, semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10",
		Filters: []semantic.Filter{{Dimension: "visitor_id", Op: "eq", Values: []string{"1"}}}}); !errors.Is(err, semantic.ErrVisitorLevel) && !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("visitor-level filter: %v", err)
	}
	if _, err := eng.Funnel(ctx, scope, 2, pages, semantic.FunnelRun{From: "2026-03-10", To: "2026-03-10"}); err == nil {
		t.Error("site outside the scope: no error")
	}
}
