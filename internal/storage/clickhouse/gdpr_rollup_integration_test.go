//go:build integration

package clickhouse

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

// TestEraseRollupIntegration: a GDPR erasure deletes the rollup states and rows (every generation) of the local days
// around the erased visits' UTC days at once, so no uniq state keeps the visitor's hashes; other days stay.
func TestEraseRollupIntegration(t *testing.T) {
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

	day := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	if err := db.WriteEvents(ctx, []event.Event{{OrgID: 1, SiteID: 1, Timestamp: day.Add(10 * time.Hour), EventID: uuid.New(),
		SessionID: 7, VisitorID: 7, Type: event.TypePageview, Path: "/", URL: "https://example.com/"}}); err != nil {
		t.Fatal(err)
	}
	for _, d := range []int{-5, -1, 0, 1} {
		for _, gen := range []uint64{1, 2} { // an old generation and the current one
			if err := db.Conn.Exec(ctx, "INSERT INTO rollup_days (org_id, site_id, day, kind, dim, value, gen) VALUES (1, 1, ?, 'session', '', '', ?)",
				day.AddDate(0, 0, d), gen); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Conn.Exec(ctx, "INSERT INTO rollup_state (org_id, site_id, day, kind, tok, gen) VALUES (1, 1, ?, 'session', 1, 2)",
			day.AddDate(0, 0, d)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DeleteVisits(ctx, 1, 1, []uint64{7}, nil, nil); err != nil {
		t.Fatal(err)
	}
	left := func(table string) []time.Time {
		t.Helper()
		var out []time.Time
		rows, err := db.Conn.Query(ctx, "SELECT DISTINCT day FROM "+table+" WHERE org_id = 1 AND site_id = 1 ORDER BY day")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var d time.Time
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d.UTC())
		}
		return out
	}
	want := []time.Time{day.AddDate(0, 0, -5)}
	for _, table := range []string{"rollup_days", "rollup_state"} {
		if got := left(table); !slices.Equal(got, want) {
			t.Errorf("%s after erasure: days %v, want only %v", table, got, want)
		}
	}
}
