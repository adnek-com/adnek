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

// TestIntegrationPaths runs Paths over hand-built visits in all three modes: reloads collapse, custom events are
// skipped, the other node folds the rest per step, drop-off per node, the range boundary, org/site scoping, filters.
func TestIntegrationPaths(t *testing.T) {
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
		org, site uint32
		id        uint64
		start     time.Time
		country   string
		steps     []string // page paths; "ev:name" is a custom event
	}
	visits := []visit{
		{1, 1, 1, day.Add(9 * time.Hour), "DE", []string{"/", "/pricing", "ev:signup", "/signup"}},
		{1, 1, 2, day.Add(10 * time.Hour), "DE", []string{"/", "/pricing", "/pricing", "/docs"}},
		{1, 1, 3, day.Add(11 * time.Hour), "DE", []string{"/", "/docs"}},
		{1, 1, 4, day.Add(12 * time.Hour), "DE", []string{"/blog", "/pricing", "/signup"}},
		{1, 1, 5, day.Add(13 * time.Hour), "DE", []string{"/"}},
		{1, 1, 9, day.Add(14 * time.Hour), "FR", []string{"/blog", "/blog", "/docs"}},
		{1, 1, 6, day.Add(-2 * time.Minute), "DE", []string{"/", "/x"}}, // starts the day before
		{2, 1, 7, day.Add(9 * time.Hour), "DE", []string{"/", "/pricing"}},
		{1, 2, 8, day.Add(9 * time.Hour), "DE", []string{"/", "/pricing"}},
	}
	var events []event.Event
	for _, v := range visits {
		for i, s := range v.steps {
			e := event.Event{OrgID: v.org, SiteID: v.site, Timestamp: v.start.Add(time.Duration(i) * 4 * time.Minute), EventID: uuid.New(),
				SessionID: v.id, VisitorID: v.id, Country: v.country, Type: event.TypePageview, Path: s}
			if name, ok := strings.CutPrefix(s, "ev:"); ok {
				e.Type, e.Name, e.Path = event.TypeEvent, name, ""
			}
			events = append(events, e)
		}
	}
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}
	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 20*time.Second)
	run := func(q semantic.PathsQuery) *semantic.Paths {
		t.Helper()
		q.From, q.To = "2026-03-10", "2026-03-10"
		res, err := eng.Paths(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}, q)
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return res
	}

	got := run(semantic.PathsQuery{Steps: 3, Nodes: 1})
	want := &semantic.Paths{Mode: semantic.PathsEntry, Visits: 6, Steps: []semantic.PathStep{
		{Step: 1, Visits: 6, DropOff: 1,
			Nodes: []semantic.PathNode{{Page: "/", Visits: 4, DropOff: 1}, {Other: true, Visits: 2}},
			Links: []semantic.PathLink{{From: "/", To: "/pricing", Visits: 2}, {From: "", To: "", Visits: 1}, {From: "", To: "/pricing", Visits: 1}, {From: "/", To: "", Visits: 1}}},
		{Step: 2, Visits: 5, DropOff: 2,
			Nodes: []semantic.PathNode{{Page: "/pricing", Visits: 3}, {Other: true, Visits: 2, DropOff: 2}},
			Links: []semantic.PathLink{{From: "/pricing", To: "/signup", Visits: 2}, {From: "/pricing", To: "", Visits: 1}}},
		{Step: 3, Visits: 3, DropOff: 3,
			Nodes: []semantic.PathNode{{Page: "/signup", Visits: 2, DropOff: 2}, {Other: true, Visits: 1, DropOff: 1}},
			Links: []semantic.PathLink{}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entry paths =\n%+v\nwant\n%+v", got, want)
	}

	// The last shown step: only paths that end there drop off (visits 3 and 9 end at /docs; 1, 2 and 4 go on).
	two := run(semantic.PathsQuery{Steps: 2, Nodes: 5})
	if len(two.Steps) != 2 || two.Steps[1].Visits != 5 || two.Steps[1].DropOff != 2 || len(two.Steps[1].Links) != 0 ||
		!reflect.DeepEqual(two.Steps[1].Nodes, []semantic.PathNode{{Page: "/pricing", Visits: 3}, {Page: "/docs", Visits: 2, DropOff: 2}}) {
		t.Errorf("entry paths, 2 steps = %+v", two)
	}
	// Backwards the same: /pricing → /docs came from / (visit 2 entered before), / and /blog entered there.
	endTwo := run(semantic.PathsQuery{EndPage: "/docs", Steps: 2})
	if len(endTwo.Steps) != 2 || endTwo.Steps[1].DropOff != 2 ||
		!reflect.DeepEqual(endTwo.Steps[1].Nodes, []semantic.PathNode{{Page: "/", Visits: 1, DropOff: 1}, {Page: "/blog", Visits: 1, DropOff: 1}, {Page: "/pricing", Visits: 1}}) {
		t.Errorf("end paths, 2 steps = %+v", endTwo)
	}
	start := run(semantic.PathsQuery{StartPage: "/pricing", Steps: 2})
	if start.Mode != semantic.PathsStart || start.Visits != 3 || len(start.Steps) != 2 ||
		!reflect.DeepEqual(start.Steps[1].Nodes, []semantic.PathNode{{Page: "/signup", Visits: 2, DropOff: 2}, {Page: "/docs", Visits: 1, DropOff: 1}}) {
		t.Errorf("start paths = %+v", start)
	}

	end := run(semantic.PathsQuery{EndPage: "/docs"})
	if end.Mode != semantic.PathsEnd || end.Visits != 3 || len(end.Steps) != 3 ||
		!reflect.DeepEqual(end.Steps[1].Nodes, []semantic.PathNode{{Page: "/", Visits: 1, DropOff: 1}, {Page: "/blog", Visits: 1, DropOff: 1}, {Page: "/pricing", Visits: 1}}) ||
		!reflect.DeepEqual(end.Steps[2].Nodes, []semantic.PathNode{{Page: "/", Visits: 1, DropOff: 1}}) {
		t.Errorf("end paths = %+v", end)
	}

	fr := run(semantic.PathsQuery{Filters: []semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"FR"}}}})
	if fr.Visits != 1 || len(fr.Steps) != 2 || fr.Steps[0].Nodes[0].Page != "/blog" || fr.Steps[1].Nodes[0].Page != "/docs" {
		t.Errorf("filtered paths = %+v", fr)
	}
	if none := run(semantic.PathsQuery{StartPage: "/nowhere"}); none.Visits != 0 || len(none.Steps) != 0 {
		t.Errorf("unknown start page = %+v", none)
	}
}
