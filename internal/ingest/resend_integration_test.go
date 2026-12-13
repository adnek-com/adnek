//go:build integration

package ingest_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/ingest"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationResentClientEvents: an SDK retry after the queue's duplicate window arrives as a new message with the
// same event ids (client eid). The events table would collapse it on merge, but visits sums would count it twice for
// good; the worker drops the known ids before writing, so the visit counts once. An event without a client id that
// arrives twice (the premise) is written twice.
func TestIntegrationResentClientEvents(t *testing.T) {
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
	en, err := enrich.New("")
	if err != nil {
		t.Fatal(err)
	}
	w := ingest.NewWorker(db, session.NewMemory(30*time.Minute, 0), en, slog.New(slog.NewTextHandler(io.Discard, nil))).
		DedupRedeliveries(db)

	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	ev := func(visitor uint64, sec int, clientEID bool) event.Raw {
		return event.Raw{EventID: uuid.New(), OrgID: 1, SiteID: 1, Timestamp: at.Add(time.Duration(sec) * time.Second),
			Type: event.TypePageview, URL: "app://com.example.shop/s" + string(rune('a'+sec)), VisitorID: visitor, ClientEID: clientEID}
	}
	batch := []event.Raw{ev(1, 0, true), ev(1, 1, true), ev(2, 0, false)}
	// The first attempt, then the resend as new messages, regrouped with another event (so another insert
	// deduplication token: ClickHouse would drop an identical block by itself).
	for _, b := range [][]event.Raw{batch, append(batch, ev(3, 0, false))} {
		commit, err := w.Handle(ctx, append([]event.Raw(nil), b...))
		if err != nil {
			t.Fatal(err)
		}
		if err := commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Conn.Query(ctx, "SELECT visitor_id, sum(pageviews) FROM visits WHERE site_id = 1 GROUP BY visitor_id ORDER BY visitor_id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[uint64]uint64{}
	for rows.Next() {
		var v, pv uint64
		if err := rows.Scan(&v, &pv); err != nil {
			t.Fatal(err)
		}
		got[v] = pv
	}
	if got[1] != 2 || got[2] != 2 {
		t.Errorf("visit pageviews %v; want 2 for the resent client events (once each), 2 for the event without eid sent twice", got)
	}
}
