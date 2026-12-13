//go:build integration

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

// TestIntegrationRollupDuplicates is the backend review's B1 scenario: a pageview stored twice by a queue redelivery
// after a successful INSERT (another insert token). The rollup must not freeze the duplicate: the visits table keeps
// it until `adnek repair-sessions`, which rebuilds the day and bumps its token, so the rollup is recomputed and agrees
// with the live path (rebuilt from events, where ClickHouse merged the duplicate away). A GDPR erasure then leaves no
// older rollup generation behind (B12).
func TestIntegrationRollupDuplicates(t *testing.T) {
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

	day := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	pv := func(session, visitor uint64, at time.Time, path string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: at, EventID: uuid.New(), SessionID: session, VisitorID: visitor,
			Type: event.TypePageview, URL: "https://a.example" + path, Path: path, Host: "a.example", EntryPath: path, Channel: "direct"}
	}
	bounce := pv(1, 1, day, "/") // a one-pageview visit
	other := []event.Event{pv(2, 2, day, "/a"), pv(2, 2, day.Add(time.Minute), "/b")}
	if err := db.WriteEvents(ctx, append([]event.Event{bounce}, other...)); err != nil {
		t.Fatal(err)
	}
	// The redelivered batch: the same pageview, regrouped with a new event, so another insert deduplication token.
	if err := db.WriteEvents(ctx, []event.Event{bounce, pv(3, 3, day.Add(time.Hour), "/c")}); err != nil {
		t.Fatal(err)
	}

	fast := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	now := day.AddDate(0, 0, 5)
	refresh := func() {
		t.Helper()
		if _, err := fast.RefreshRollups(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	refresh() // computed while the duplicate is still unmerged
	if err := db.Conn.Exec(ctx, "OPTIMIZE TABLE events FINAL"); err != nil {
		t.Fatal(err)
	}

	s := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	compare := func(name string, metrics []string, wantServed bool) {
		t.Helper()
		q := semantic.Query{SiteIDs: []uint32{1}, From: "2026-02-10", To: "2026-02-10", Metrics: metrics}
		if got := semantic.UsesRollup(ctx, fast, 1, q); got != wantServed {
			t.Fatalf("%s: rollup serves it = %v, want %v", name, got, wantServed)
		}
		rolled, err := fast.Run(ctx, s, q)
		if err != nil {
			t.Fatal(err)
		}
		q.Filters = []semantic.Filter{{Dimension: "page", Op: "starts_with", Values: []string{"/"}}} // every page: live path
		live, err := fast.Run(ctx, s, q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(rolled.Rows, live.Rows) {
			t.Errorf("%s: rollup %v, live %v", name, rolled.Rows, live.Rows)
		}
	}

	// The sessions table summed the duplicate (2 actions: no bounce). Repair the day, recompute.
	if _, err := db.RepairSessions(ctx, day, day, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RepairSessions(ctx, now, now, now); err == nil {
		t.Error("repairing today must be refused")
	}
	if got := semantic.UsesRollup(ctx, fast, 1, semantic.Query{SiteIDs: []uint32{1}, From: "2026-02-10", To: "2026-02-10",
		Metrics: []string{"bounce_rate"}}); got {
		t.Error("the repair must outdate the day's rollup")
	}
	refresh()
	compare("session mode after repair", []string{"visits", "pageviews", "bounce_rate"}, true)

	// GDPR erasure of visit 1: the day is recomputed and no older generation keeps its visitor hash.
	if err := db.DeleteVisits(ctx, 1, 1, []uint64{1}, nil, nil); err != nil {
		t.Fatal(err)
	}
	refresh()
	var gens uint64
	if err := db.Conn.QueryRow(ctx, "SELECT max(n) FROM (SELECT count(DISTINCT gen) AS n FROM rollup_days GROUP BY site_id, day, kind)").
		Scan(&gens); err != nil {
		t.Fatal(err)
	}
	if gens != 1 {
		t.Errorf("rollup generations per day after recompute = %d, want 1", gens)
	}
	compare("after erasure", []string{"pageviews", "visitors"}, true)
}
