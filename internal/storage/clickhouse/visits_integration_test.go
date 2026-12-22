//go:build integration

package clickhouse

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

// TestVisitsRename: migration 00012 renames sessions to visits with its rows (a visit stored with the 0.0.x channel
// website keeps it, semantic maps it at query time), new events reach visits through visits_mv, and the Merge table
// sessions still answers the previous release's reads (with FINAL) during the rolling update, until 00046 drops it.
func TestVisitsRename(t *testing.T) {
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
	if err := migrate(ctx, url, 11); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	ev := func(session uint64, _, channel string, ts time.Time) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: ts, EventID: uuid.New(), SessionID: session, VisitorID: session,
			Type: "pageview", URL: "https://shop.example/", Path: "/", Host: "shop.example", Channel: channel, Referrer: "https://blog.example/",
			ReferrerHost: "blog.example", EntryPath: "/"}
	}
	// Written with the columns of 00011 (later migrations add more).
	cols := columns[:slices.Index(columns, "platform")+1]
	batch, err := db.Conn.PrepareBatch(ctx, "INSERT INTO events ("+strings.Join(cols, ", ")+")")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []event.Event{ev(1, "a", "website", at), ev(1, "b", "website", at.Add(time.Minute)), ev(2, "c", "direct", at)} {
		if err := batch.Append(row(&e)[:len(cols)]...); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, url, 45); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteEvents(ctx, []event.Event{ev(3, "d", "other_websites", at.Add(time.Hour)), ev(1, "e", "website", at.Add(2*time.Minute))}); err != nil {
		t.Fatal(err)
	}

	type visit struct {
		Session uint64
		Actions uint64
		Channel string
	}
	read := func(table string) []visit {
		t.Helper()
		rows, err := db.Conn.Query(ctx, "SELECT session_id, sum(actions), any(channel) FROM "+table+" FINAL GROUP BY session_id ORDER BY session_id")
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		defer rows.Close()
		var out []visit
		for rows.Next() {
			var v visit
			if err := rows.Scan(&v.Session, &v.Actions, &v.Channel); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	want := []visit{{1, 3, "website"}, {2, 1, "direct"}, {3, 1, "other_websites"}}
	for _, table := range []string{"visits", "sessions"} {
		if got := read(table); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Errorf("%s = %v, want %v", table, got, want)
		}
	}
	var views uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name IN ('sessions_mv', 'visits_mv')").
		Scan(&views); err != nil || views != 1 {
		t.Errorf("views = %d, %v; want visits_mv only", views, err)
	}
	if err := Migrate(ctx, url); err != nil { // 00046: the release after the rename drops the compat table
		t.Fatal(err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'sessions'").
		Scan(&views); err != nil || views != 0 {
		t.Errorf("sessions after 00046 = %d, %v; want dropped", views, err)
	}
}
