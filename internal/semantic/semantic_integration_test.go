//go:build integration

// External test package: it may import storage to create and fill the events table (the production
// semantic package does not).
package semantic_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

func TestIntegrationEngine(t *testing.T) {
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

	// Four visits on 2026-01-15 (UTC):
	//   A visitor 1: / → /pricing → signup event   3 actions, 60 s, entry /
	//   B visitor 2: /pricing                       bounce, entry /pricing
	//   C visitor 1: / → outlink                    2 actions, 20 s, entry /
	//   D visitor 3: signup event on /pricing only  bounce, entry /pricing (no pageview)
	// and one visit across midnight:
	//   E visitor 4: 2026-01-16 23:59:50 / → 2026-01-17 00:00:10 /pricing   2 actions, 20 s
	day := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	ev := func(session, visitor uint64, at time.Duration, typ, path, name, entry string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(at), EventID: uuid.New(), SessionID: session, VisitorID: visitor,
			Type: typ, Path: path, URL: "https://example.com" + path, Name: name, EntryPath: entry, Channel: "direct"}
	}
	events := []event.Event{
		ev(1, 1, 10*time.Hour, event.TypePageview, "/", "", "/"),
		ev(1, 1, 10*time.Hour+30*time.Second, event.TypePageview, "/pricing", "", "/"),
		ev(1, 1, 10*time.Hour+60*time.Second, event.TypeEvent, "/pricing", "signup", "/"),
		ev(2, 2, 11*time.Hour, event.TypePageview, "/pricing", "", "/pricing"),
		ev(3, 1, 12*time.Hour, event.TypePageview, "/", "", "/"),
		ev(3, 1, 12*time.Hour+20*time.Second, event.TypeOutlink, "/", "https://other.example/", "/"),
		ev(4, 3, 13*time.Hour, event.TypeEvent, "/pricing", "signup", "/pricing"),
		ev(5, 4, 48*time.Hour-10*time.Second, event.TypePageview, "/", "", "/"),
		ev(5, 4, 48*time.Hour+10*time.Second, event.TypePageview, "/pricing", "", "/"),
	}
	foreign := ev(9, 9, 10*time.Hour, event.TypePageview, "/", "", "/")
	foreign.OrgID = 2
	batch := append(events, foreign)
	for range 2 { // the second write is a retried INSERT: dropped by its deduplication token (reports read without FINAL)
		if err := db.WriteEvents(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	base := semantic.Query{SiteIDs: []uint32{1}, From: "2026-01-15", To: "2026-01-15"}
	tests := []struct {
		name       string
		q          semantic.Query
		wantRows   [][]any
		wantTotals map[string]any
	}{
		{
			name:     "visit metrics",
			q:        semantic.Query{Metrics: []string{"bounce_rate", "avg_visit_duration", "visits", "visitors", "pageviews", "events", "outlinks"}},
			wantRows: [][]any{{50.0, 20.0, uint64(4), uint64(3), uint64(4), uint64(2), uint64(1)}},
		},
		{
			name:     "per-page visitors never exceed pageviews",
			q:        semantic.Query{Metrics: []string{"visitors", "visits", "pageviews"}, Dimensions: []string{"page"}, Sort: []semantic.Sort{{Field: "page"}}},
			wantRows: [][]any{{"/", uint64(1), uint64(2), uint64(2)}, {"/pricing", uint64(2), uint64(2), uint64(2)}},
		},
		{
			name: "totals cover all groups, not just the limited page",
			q: semantic.Query{Metrics: []string{"pageviews", "visitors"}, Dimensions: []string{"page"},
				Sort: []semantic.Sort{{Field: "page"}}, Limit: 1, Totals: true},
			wantRows:   [][]any{{"/", uint64(2), uint64(1)}},
			wantTotals: map[string]any{"pageviews": uint64(4), "visitors": uint64(2)},
		},
		{
			// ui-review: the Events table showed site-wide visitors and a "Not set" row of pageviews.
			name: "event name breakdown counts visitors who triggered the event, totals too",
			q: semantic.Query{Metrics: []string{"events", "visitors"}, Dimensions: []string{"event_name"},
				Sort: []semantic.Sort{{Field: "event_name"}}, Totals: true},
			wantRows:   [][]any{{"https://other.example/", uint64(0), uint64(1)}, {"signup", uint64(2), uint64(2)}},
			wantTotals: map[string]any{"events": uint64(2), "visitors": uint64(2)}, // visitors 1 and 3, not 2 (pageview only)
		},
		{
			name:       "ungrouped totals equal the row",
			q:          semantic.Query{Metrics: []string{"visits"}, Totals: true},
			wantRows:   [][]any{{uint64(4)}},
			wantTotals: map[string]any{"visits": uint64(4)},
		},
		{
			name: "session mode by entry page with totals",
			q: semantic.Query{Metrics: []string{"visits", "bounce_rate", "avg_visit_duration"}, Dimensions: []string{"entry_page"},
				Sort: []semantic.Sort{{Field: "entry_page"}}, Totals: true},
			wantRows:   [][]any{{"/", uint64(2), 0.0, 40.0}, {"/pricing", uint64(2), 100.0, 0.0}},
			wantTotals: map[string]any{"visits": uint64(4), "bounce_rate": 50.0, "avg_visit_duration": 20.0},
		},
		{
			name:       "session mode by day",
			q:          semantic.Query{Metrics: []string{"visits", "bounce_rate"}, Interval: "day", Totals: true},
			wantRows:   [][]any{{"2026-01-15", uint64(4), 50.0}},
			wantTotals: map[string]any{"visits": uint64(4), "bounce_rate": 50.0},
		},
		{
			name: "event filter selects visits containing a match",
			q: semantic.Query{Metrics: []string{"visits", "bounce_rate", "pageviews", "events"},
				Filters: []semantic.Filter{{Dimension: "event_name", Op: "eq", Values: []string{"signup"}}}},
			wantRows: [][]any{{uint64(2), 50.0, uint64(0), uint64(2)}}, // A and D; only the signups count
		},
		// A visit-level metric must not change the count metrics next to it.
		{
			name: "page filter in event mode",
			q: semantic.Query{Metrics: []string{"pageviews", "visits"},
				Filters: []semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}},
			wantRows: [][]any{{uint64(2), uint64(2)}}, // A and B
		},
		{
			name: "page filter in session mode keeps pageviews and visits",
			q: semantic.Query{Metrics: []string{"pageviews", "visits", "bounce_rate"},
				Filters: []semantic.Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}},
			wantRows: [][]any{{uint64(2), uint64(2), 50.0}}, // A and B, not D (no pageview)
		},
		{
			name:     "visit across midnight counts on its start day, whole",
			q:        semantic.Query{From: "2026-01-16", To: "2026-01-16", Metrics: []string{"visits", "bounce_rate", "avg_visit_duration"}},
			wantRows: [][]any{{uint64(1), 0.0, 20.0}},
		},
		{
			name:     "visit across midnight is not counted again the next day",
			q:        semantic.Query{From: "2026-01-17", To: "2026-01-17", Metrics: []string{"visits", "bounce_rate"}},
			wantRows: [][]any{{uint64(0), nil}},
		},
		{
			name:     "visit across midnight counts once over both days",
			q:        semantic.Query{From: "2026-01-16", To: "2026-01-17", Metrics: []string{"visits", "bounce_rate"}},
			wantRows: [][]any{{uint64(1), 0.0}},
		},
		{
			name: "negative event filter selects visits without a match",
			q: semantic.Query{Metrics: []string{"visits", "bounce_rate", "visitors"},
				Filters: []semantic.Filter{{Dimension: "event_name", Op: "neq", Values: []string{"signup"}}}},
			wantRows: [][]any{{uint64(2), 50.0, uint64(2)}}, // B and C
		},
		{
			name: "session-level filter goes to WHERE",
			q: semantic.Query{Metrics: []string{"visits", "avg_visit_duration"},
				Filters: []semantic.Filter{{Dimension: "entry_page", Op: "eq", Values: []string{"/"}}}},
			wantRows: [][]any{{uint64(2), 40.0}}, // A and C
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := tt.q
			q.SiteIDs = base.SiteIDs
			if q.From == "" {
				q.From, q.To = base.From, base.To
			}
			res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: q.SiteIDs}, q)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Rows, tt.wantRows) {
				t.Errorf("rows = %#v, want %#v", res.Rows, tt.wantRows)
			}
			if !reflect.DeepEqual(res.Totals, tt.wantTotals) {
				t.Errorf("totals = %#v, want %#v", res.Totals, tt.wantTotals)
			}
		})
	}

	// T-14: visit_bot flags 3+ actions within 1 s. Site 2, so the cases above keep their numbers:
	// visit 20 loads three pages in 0.6 s, visit 21 is visit A's pace.
	bot := func(session uint64, at time.Duration, path string) event.Event {
		e := ev(session, session, at, event.TypePageview, path, "", "/")
		e.SiteID = 2
		return e
	}
	if err := db.WriteEvents(ctx, []event.Event{
		bot(20, 9*time.Hour, "/"), bot(20, 9*time.Hour+300*time.Millisecond, "/a"), bot(20, 9*time.Hour+600*time.Millisecond, "/b"),
		bot(21, 9*time.Hour, "/"), bot(21, 9*time.Hour+30*time.Second, "/a"), bot(21, 9*time.Hour+60*time.Second, "/b"),
	}); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]semantic.Query{
		"by visit_bot": {Metrics: []string{"visits"}, Dimensions: []string{"visit_bot"}, Sort: []semantic.Sort{{Field: "visit_bot"}}},
		"without suspected bots": {Metrics: []string{"visits"},
			Filters: []semantic.Filter{{Dimension: "visit_bot", Op: "eq", Values: []string{"not suspected"}}}},
	} {
		q.SiteIDs, q.From, q.To = []uint32{2}, base.From, base.To
		res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: q.SiteIDs}, q)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := [][]any{{"not suspected", uint64(1)}, {"suspected", uint64(1)}}
		if len(q.Filters) > 0 {
			want = [][]any{{uint64(1)}}
		}
		if !reflect.DeepEqual(res.Rows, want) {
			t.Errorf("%s: rows = %#v, want %#v", name, res.Rows, want)
		}
	}
}
