//go:build integration

package clickhouse

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

func TestDeleteSiteEventsIntegration(t *testing.T) {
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
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	ev := func(org, site uint32, at time.Time) event.Event {
		return event.Event{OrgID: org, SiteID: site, Timestamp: at, EventID: uuid.New(), Type: event.TypePageview}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 1, t0), ev(1, 1, t0.AddDate(0, -2, 0)), // two partitions
		ev(1, 2, t0), // sibling site of the same org: kept
		ev(2, 1, t0), // same site id under another org (cannot happen, but the org bound must hold): kept
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSiteEvents(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"events", "sessions"} { // sessions: filled by sessions_mv, one row per visit and day
		count := func(org, site uint32) (n uint64) {
			if err := db.Conn.QueryRow(ctx, "SELECT count() FROM "+table+" WHERE org_id = ? AND site_id = ?", org, site).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		if n := count(1, 1); n != 0 {
			t.Errorf("%s of deleted site = %d, want 0", table, n)
		}
		if count(1, 2) != 1 || count(2, 1) != 1 {
			t.Errorf("other sites lost %s: org1/site2 = %d, org2/site1 = %d", table, count(1, 2), count(2, 1))
		}
	}
	if err := db.DeleteSiteEvents(ctx, 1, 1); err != nil { // idempotent
		t.Errorf("second delete: %v", err)
	}
}
