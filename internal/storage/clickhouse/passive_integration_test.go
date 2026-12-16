//go:build integration

package clickhouse

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

// TestIntegrationVisitlessPassive upgrades a database with visits the previous release opened for a passive event
// alone (a tab left open past the timeout: "0 s, 0 actions"): 00035 writes no visit row for a visitless (session_id 0)
// form, media, content impression or product view, keeps the old rows, and repair-sessions removes them by making their
// events visitless, while a visit whose pageview is the evening before keeps its night's engagement.
func TestIntegrationVisitlessPassive(t *testing.T) {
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
	if err := migrate(ctx, url, 34); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	ev := func(typ string, session uint64, at time.Duration) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(at), EventID: uuid.New(), SessionID: session, VisitorID: session + 100,
			Type: typ, Path: "/", URL: "https://shop.example/"}
	}
	// The previous release: visit 5 a pageview with a form, 7 from 23:58 with its engagement after midnight, 8 and 9
	// opened by passive events alone.
	if err := db.WriteEvents(ctx, []event.Event{
		ev(event.TypePageview, 5, 9*time.Hour), ev(event.TypeForm, 5, 9*time.Hour+time.Minute),
		ev(event.TypePageview, 7, -2*time.Minute), ev(event.TypeEngagement, 7, 2*time.Minute),
		ev(event.TypeEngagement, 8, 10*time.Hour),
		ev(event.TypeMedia, 9, 11*time.Hour), ev(event.TypeProductView, 9, 11*time.Hour+time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteEvents(ctx, []event.Event{ // this release: without a live visit they are visitless
		ev(event.TypeForm, 0, 12*time.Hour), ev(event.TypeMedia, 0, 12*time.Hour), ev(event.TypeContentImpression, 0, 12*time.Hour),
		ev(event.TypeProductView, 0, 12*time.Hour), ev(event.TypeException, 0, 12*time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	sessions := func() []uint64 {
		t.Helper()
		rows, err := db.Conn.Query(ctx, "SELECT DISTINCT session_id FROM visits FINAL WHERE org_id = 1 ORDER BY session_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []uint64
		for rows.Next() {
			var id uint64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		return out
	}
	if got := sessions(); !reflect.DeepEqual(got, []uint64{5, 7, 8, 9}) {
		t.Errorf("visits after the upgrade: %v, want the old ones and no visitless row", got)
	}

	if _, err := db.RepairSessions(ctx, day.AddDate(0, 0, -1), day, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := sessions(); !reflect.DeepEqual(got, []uint64{5, 7}) {
		t.Errorf("visits after repair: %v, want 5 and 7", got)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events WHERE org_id = 1 AND session_id = 0").Scan(&n); err != nil || n != 8 {
		t.Errorf("visitless events after repair: %d (%v), want 8 (5 new, 3 of the passive visits)", n, err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events WHERE org_id = 1 AND session_id = 7").Scan(&n); err != nil || n != 2 {
		t.Errorf("events of visit 7 after repair: %d (%v), want 2", n, err)
	}
}
