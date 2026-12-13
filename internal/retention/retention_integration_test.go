//go:build integration

// External test package: it wires the real Postgres and ClickHouse stores (the production package does not).
package retention_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/retention"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

func TestIntegrationRetention(t *testing.T) {
	ctx := authz.System(t.Context()) // seeding and checks act as the operator (every org, row-level security)
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, _ := pgc.ConnectionString(ctx, "sslmode=disable")
	chURL, _ := chc.ConnectionString(ctx)
	if err := postgres.Migrate(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, chURL); err != nil {
		t.Fatal(err)
	}
	pg, err := postgres.Open(ctx, pgURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	ch, err := clickhouse.Open(ctx, chURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Close() })

	org, _ := pg.CreateOrg(ctx, "Acme")
	short, _ := pg.CreateSite(ctx, org.ID, "Short", "short.example", "", "") // 6 months
	keep, _ := pg.CreateSite(ctx, org.ID, "Forever", "keep.example", "", "") // 0 = forever
	def, _ := pg.CreateSite(ctx, org.ID, "Default", "def.example", "", "")   // 25 months
	set := func(id uint32, months int) {
		p := sites.DefaultPrivacy()
		p.RetentionMonths = months
		if _, err := pg.UpdatePrivacy(ctx, org.ID, id, p); err != nil {
			t.Fatal(err)
		}
	}
	set(short.ID, 6)
	set(keep.ID, 0)

	now := time.Now().UTC()
	ages := []time.Duration{24 * time.Hour, 200 * 24 * time.Hour, 900 * 24 * time.Hour} // 1 day, ~6.6 and ~30 months
	var evs []event.Event
	for _, s := range []sites.Site{short, keep, def} {
		for _, age := range ages {
			evs = append(evs, event.Event{OrgID: org.ID, SiteID: s.ID, Timestamp: now.Add(-age).Truncate(time.Millisecond),
				EventID: uuid.New(), Type: event.TypePageview, URL: "https://x.example/", Path: "/"})
		}
	}
	if err := ch.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}
	count := func(siteID uint32) uint64 {
		var n uint64
		if err := ch.Conn.QueryRow(ctx, "SELECT count() FROM events FINAL WHERE org_id = ? AND site_id = ?", org.ID, siteID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	job := &retention.Job{Store: pg, Events: ch, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Another pod holds the lock: nothing runs.
	unlock, ok, err := pg.TryAdvisoryLock(ctx, retention.LockKey)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if ran, err := job.RunOnce(ctx); ran || err != nil {
		t.Fatalf("locked run: ran=%v err=%v", ran, err)
	}
	if count(short.ID) != 3 {
		t.Fatal("a run happened while the lock was held")
	}
	unlock()

	if ran, err := job.RunOnce(ctx); !ran || err != nil {
		t.Fatalf("run: ran=%v err=%v", ran, err)
	}
	if got := []uint64{count(short.ID), count(keep.ID), count(def.ID)}; got[0] != 1 || got[1] != 3 || got[2] != 2 {
		t.Fatalf("rows per site (6 months, forever, 25 months) = %v, want [1 3 2]", got)
	}
	if p, _ := pg.GetPrivacy(ctx, org.ID, short.ID); p.RetentionRanAt == nil {
		t.Error("last run not recorded")
	}

	// Same day again: every site already ran, so nothing is deleted even with new old rows.
	old := event.Event{OrgID: org.ID, SiteID: short.ID, Timestamp: now.AddDate(-1, 0, 0), EventID: uuid.New(), Type: event.TypePageview}
	if err := ch.WriteEvents(ctx, []event.Event{old}); err != nil {
		t.Fatal(err)
	}
	if ran, err := job.RunOnce(ctx); !ran || err != nil {
		t.Fatalf("second run: ran=%v err=%v", ran, err)
	}
	if count(short.ID) != 2 {
		t.Error("second run on the same day deleted again")
	}

	// The next day it runs again.
	job.Now = func() time.Time { return now.Add(24 * time.Hour) }
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if count(short.ID) != 1 {
		t.Error("next day's run did not delete")
	}
}
