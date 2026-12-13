//go:build integration

package clickhouse

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/benchdata"
	"github.com/adnek-com/adnek/internal/event"
)

// TestSessionsBackfillAndView: events written before migration 00004 (backfill) and after it (sessions_mv, in
// small batches that split visits) give the same per-visit aggregates as grouping the raw events.
func TestSessionsBackfillAndView(t *testing.T) {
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
	if err := migrate(ctx, url, 3); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	dev, err := benchdata.Devices()
	if err != nil {
		t.Fatal(err)
	}
	sites := []benchdata.Site{{ID: 1, OrgID: 1, Domain: "shop.example"}, {ID: 2, OrgID: 1, Domain: "blog.example"}}
	g := benchdata.New(42, sites, nil)
	first := time.Date(2026, 1, 30, 0, 0, 0, 0, time.UTC) // across a month boundary
	var evs []event.Event
	for i := range 3000 {
		v := g.Visit()
		day := g.Intn(4)
		at := first.AddDate(0, 0, day).Add(time.Duration(g.Hour())*time.Hour + time.Duration(g.Intn(3600))*time.Second)
		if i%5 == 0 { // many visits across midnight
			at = first.AddDate(0, 0, day+1).Add(-time.Duration(1+g.Intn(300)) * time.Second)
		}
		evs = g.Events(&v, at, benchdata.VisitorID(&v, day), dev, evs)
	}
	slices.SortFunc(evs, func(a, b event.Event) int { return a.Timestamp.Compare(b.Timestamp) })
	cut := first.AddDate(0, 0, 2).Add(-2 * time.Minute) // visits around this cut have actions on both sides
	split := slices.IndexFunc(evs, func(e event.Event) bool { return !e.Timestamp.Before(cut) })
	write := func(evs []event.Event) {
		for b := range slices.Chunk(evs, 300) { // like the worker: small blocks, visits split across them
			if err := db.WriteEvents(ctx, b); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Before migration 00005 the events table has no ecommerce columns (before 00008 no device_model, before 00011 no app
	// columns): write those rows with the columns of then.
	old := slices.Index(columns, "revenue") // the columns of 00001-00003
	for b := range slices.Chunk(evs[:split], 300) {
		batch, err := db.Conn.PrepareBatch(ctx, "INSERT INTO events ("+strings.Join(columns[:old], ", ")+")")
		if err != nil {
			t.Fatal(err)
		}
		for i := range b {
			if err := batch.Append(row(&b[i])[:old]...); err != nil {
				t.Fatal(err)
			}
		}
		if err := batch.Send(); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, url); err != nil { // 00004: table, view, backfill
		t.Fatal(err)
	}
	write(evs[split:])

	const visit = "org_id, site_id, session_id, %s, any(entry_path), any(referrer_host), any(channel), any(utm_source)," +
		" any(utm_medium), any(utm_campaign), any(utm_term), any(utm_content), any(country), any(region), any(city)," +
		" any(device_type), any(os), any(browser), any(browser_version), any(screen), any(language)"
	fromSessions := "SELECT " + fmt.Sprintf(visit, "any(visitor_id), min(start), max(end), sum(actions), sum(pageviews), sum(events), sum(outlinks), sum(downloads)") +
		" FROM visits GROUP BY org_id, site_id, session_id"
	fromEvents := "SELECT " + fmt.Sprintf(visit, "any(visitor_id), min(ts), max(ts), count(), countIf(type = 'pageview'), countIf(type = 'event'), countIf(type = 'outlink'), countIf(type = 'download')") +
		" FROM events GROUP BY org_id, site_id, session_id"
	var visits, rows, onlyS, onlyE uint64
	if err := db.Conn.QueryRow(ctx, "SELECT (SELECT count() FROM ("+fromEvents+")), (SELECT count() FROM visits),"+
		" (SELECT count() FROM ("+fromSessions+" EXCEPT "+fromEvents+")), (SELECT count() FROM ("+fromEvents+" EXCEPT "+fromSessions+"))").
		Scan(&visits, &rows, &onlyS, &onlyE); err != nil {
		t.Fatal(err)
	}
	if visits != 3000 || onlyS != 0 || onlyE != 0 {
		t.Errorf("visits %d (want 3000), only in sessions %d, only in events %d", visits, onlyS, onlyE)
	}
	if rows <= visits {
		t.Errorf("sessions rows = %d, want more than %d visits (split blocks and midnight rows not yet merged)", rows, visits)
	}
	var spanning uint64 // the invariant semantic.sessionsSource relies on: no row spans a UTC midnight
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM visits WHERE toDate(start) != toDate(end)").Scan(&spanning); err != nil || spanning != 0 {
		t.Errorf("rows spanning midnight = %d, %v", spanning, err)
	}
}
