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

// TestStacksCleanupIntegration: GDPR erasure deletes the stack samples of the erased visits' exception groups and
// versions (others stay), and retention deletes old samples even when its stacks DELETE failed once after the events
// query had matched (a rerun must not skip them).
func TestStacksCleanupIntegration(t *testing.T) {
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

	day := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	exc := func(site uint32, session uint64, min int, fp, version string) event.Event {
		return event.Event{OrgID: 1, SiteID: site, Timestamp: day.Add(time.Duration(min) * time.Minute), EventID: uuid.New(),
			SessionID: session, VisitorID: session, Type: event.TypeException, Name: "StateError", Path: "/",
			URL: "app://com.example.shop/", AppVersion: version, Stack: "#0 pay (pay.dart:1:1) visit " + string(rune('0'+session)),
			Props: map[string]string{event.PropFingerprint: fp, event.PropMessage: "m", event.PropFatal: "1"}}
	}
	if err := db.WriteEvents(ctx, []event.Event{
		exc(1, 1, 0, "aaaaaaaaaaaaaaaa", "1.0"), // the erased visit
		exc(1, 2, 1, "aaaaaaaaaaaaaaaa", "1.1"), // same group, other version: stays
		exc(1, 3, 2, "bbbbbbbbbbbbbbbb", "1.0"), // other group: stays
		exc(2, 1, 0, "aaaaaaaaaaaaaaaa", "1.0"), // other site, same session id: stays
	}); err != nil {
		t.Fatal(err)
	}
	stacks := func() [][]any {
		t.Helper()
		rows, err := db.Conn.Query(ctx, "SELECT site_id, fingerprint, app_version FROM app_exception_stacks FINAL ORDER BY site_id, fingerprint, app_version")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out [][]any
		for rows.Next() {
			var site uint32
			var fp, v string
			if err := rows.Scan(&site, &fp, &v); err != nil {
				t.Fatal(err)
			}
			out = append(out, []any{site, fp, v})
		}
		return out
	}

	if err := db.DeleteVisits(ctx, 1, 1, []uint64{1}, nil, nil); err != nil {
		t.Fatal(err)
	}
	want := [][]any{{uint32(1), "aaaaaaaaaaaaaaaa", "1.1"}, {uint32(1), "bbbbbbbbbbbbbbbb", "1.0"}, {uint32(2), "aaaaaaaaaaaaaaaa", "1.0"}}
	if got := stacks(); !reflect.DeepEqual(got, want) {
		t.Errorf("after erasure: %v, want %v", got, want)
	}
	if err := db.DeleteVisits(ctx, 1, 1, []uint64{9}, nil, nil); err != nil { // no exceptions: nothing to delete
		t.Fatal(err)
	}

	// Retention: the stacks DELETE fails (table renamed away) after the old events were counted.
	if err := db.Conn.Exec(ctx, "RENAME TABLE app_exception_stacks TO app_exception_stacks_away"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeleteEventsBefore(ctx, 1, 1, day.Add(time.Hour)); err == nil {
		t.Fatal("retention without the stacks table succeeded (test premise)")
	}
	if err := db.Conn.Exec(ctx, "RENAME TABLE app_exception_stacks_away TO app_exception_stacks"); err != nil {
		t.Fatal(err)
	}
	if n, err := db.DeleteEventsBefore(ctx, 1, 1, day.Add(time.Hour)); err != nil || n != 2 {
		t.Fatalf("retention rerun: %d, %v; want the 2 old events", n, err)
	}
	if got := stacks(); !reflect.DeepEqual(got, want[2:]) {
		t.Errorf("after retention: %v, want only site 2's sample", got)
	}
}
