//go:build integration

package clickhouse

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestActivityIntegration(t *testing.T) {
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

	t0 := time.Date(2026, 3, 1, 10, 0, 0, 123e6, time.UTC)
	ev := func(org, site uint32, at time.Time) event.Event {
		return event.Event{OrgID: org, SiteID: site, Timestamp: at, EventID: uuid.New(), Type: event.TypePageview}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		ev(1, 1, t0.Add(time.Hour)), ev(1, 1, t0), ev(1, 1, t0.Add(48*time.Hour)),
		ev(1, 2, t0),
		ev(2, 3, t0.Add(-time.Hour)), // other org: must not leak
	}); err != nil {
		t.Fatal(err)
	}

	got, err := db.Activity(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]sites.Activity{
		1: {FirstEventAt: t0, LastEventAt: t0.Add(48 * time.Hour)},
		2: {FirstEventAt: t0, LastEventAt: t0},
	}
	if len(got) != len(want) {
		t.Fatalf("Activity(1) = %v, want %v", got, want)
	}
	for id, w := range want {
		if g := got[id]; !g.FirstEventAt.Equal(w.FirstEventAt) || !g.LastEventAt.Equal(w.LastEventAt) {
			t.Errorf("site %d = %+v, want %+v", id, g, w)
		}
	}
	if got, err := db.Activity(ctx, 99); err != nil || len(got) != 0 {
		t.Errorf("Activity(unknown org) = %v, %v; want empty", got, err)
	}
}
