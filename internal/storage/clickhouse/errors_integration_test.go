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

// TestErrorTrackingMigrationsIntegration upgrades a database with data of the previous release: 00030 keeps the old
// visit rows and from then on counts exceptions as passive and leaves visitless ones (session_id 0) out of the visits;
// 00031 keeps the old stack samples and keys new ones by release with their visitor, which GDPR erasure uses.
func TestErrorTrackingMigrationsIntegration(t *testing.T) {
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
	if err := migrate(ctx, url, 29); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// This writer also writes the columns of 00032 and 00033 (the previous release wrote without them); both migrations
	// add them IF NOT EXISTS.
	for _, col := range []string{"network_type", "sdk"} {
		if err := db.Conn.Exec(ctx, "ALTER TABLE events ADD COLUMN "+col+" LowCardinality(String)"); err != nil {
			t.Fatal(err)
		}
	}

	day := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	ev := func(typ string, session, visitor uint64, min int) event.Event {
		e := event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(min) * time.Minute), EventID: uuid.New(),
			SessionID: session, VisitorID: visitor, Type: typ, Path: "/", URL: "https://shop.example/"}
		if typ == event.TypeException {
			e.Name, e.Props = "TypeError", map[string]string{event.PropFingerprint: "aaaaaaaaaaaaaaaa", event.PropMessage: "m", event.PropFatal: "1"}
		}
		return e
	}
	// The previous release: an exception inside a visit counted as an action; its stack sample has no release.
	if err := db.WriteEvents(ctx, []event.Event{ev(event.TypePageview, 5, 50, 0), ev(event.TypeException, 5, 50, 1)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Conn.Exec(ctx, "INSERT INTO app_exception_stacks (org_id, site_id, fingerprint, app_version, ts, type, message, stack)"+
		" VALUES (1, 1, 'aaaaaaaaaaaaaaaa', '', ?, 'TypeError', 'm', 'old stack')", day); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}

	type visit struct {
		Session           uint64
		Actions, Exc, Pvs uint64
	}
	visits := func() []visit {
		t.Helper()
		rows, err := db.Conn.Query(ctx, "SELECT session_id, actions, exceptions, pageviews FROM visits FINAL WHERE org_id = 1 ORDER BY session_id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []visit
		for rows.Next() {
			var v visit
			if err := rows.Scan(&v.Session, &v.Actions, &v.Exc, &v.Pvs); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		return out
	}
	if got := visits(); !reflect.DeepEqual(got, []visit{{5, 2, 1, 1}}) {
		t.Fatalf("old visit rows changed by the migration: %+v", got)
	}

	// The new rules: an exception in a visit is passive like a form or media event (00024); one without a visit gets no
	// visit row.
	joined, visitless := ev(event.TypeException, 6, 60, 3), ev(event.TypeException, 0, 90, 4)
	joined.Stack, visitless.Stack = "at a (x.js:1:1)", "at b (x.js:1:1)"
	joined.Props[event.PropRelease] = "r1"
	visitless.Props = map[string]string{event.PropFingerprint: "bbbbbbbbbbbbbbbb", event.PropMessage: "m", event.PropRelease: "r2"}
	other := ev(event.TypeException, 6, 60, 5)
	other.Stack, other.Props[event.PropRelease] = "at a (x.js:2:2)", "r3"
	if err := db.WriteEvents(ctx, []event.Event{ev(event.TypePageview, 6, 60, 2), joined, visitless, other,
		ev(event.TypeForm, 6, 60, 2), ev(event.TypeMedia, 6, 60, 3)}); err != nil {
		t.Fatal(err)
	}
	if got := visits(); !reflect.DeepEqual(got, []visit{{5, 2, 1, 1}, {6, 1, 2, 1}}) {
		t.Errorf("visit rows after the upgrade: %+v", got)
	}

	type sample struct {
		FP, Release, Stack string
		Visitor            uint64
	}
	samples := func() []sample {
		t.Helper()
		rows, err := db.Conn.Query(ctx, "SELECT fingerprint, release, stack, visitor_id FROM app_exception_stacks FINAL ORDER BY fingerprint, release")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []sample
		for rows.Next() {
			var s sample
			if err := rows.Scan(&s.FP, &s.Release, &s.Stack, &s.Visitor); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	want := []sample{{"aaaaaaaaaaaaaaaa", "", "old stack", 0}, {"aaaaaaaaaaaaaaaa", "r1", "at a (x.js:1:1)", 60},
		{"aaaaaaaaaaaaaaaa", "r3", "at a (x.js:2:2)", 60}, {"bbbbbbbbbbbbbbbb", "r2", "at b (x.js:1:1)", 90}}
	if got := samples(); !reflect.DeepEqual(got, want) {
		t.Errorf("samples:\n got %+v\nwant %+v", got, want)
	}

	// Repairing the closed day applies the new rule to the old visit too and still adds no visitless row.
	if _, err := db.RepairSessions(ctx, day, day, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := visits(); !reflect.DeepEqual(got, []visit{{5, 1, 1, 1}, {6, 1, 2, 1}}) {
		t.Errorf("visit rows after repair: %+v", got)
	}

	// Erasing the visitless exception and its visitor removes the event and the visitor's samples, nothing else.
	if err := db.DeleteVisits(ctx, 1, 1, nil, []uuid.UUID{visitless.EventID}, []uint64{90}); err != nil {
		t.Fatal(err)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events WHERE org_id = 1 AND session_id = 0").Scan(&n); err != nil || n != 0 {
		t.Errorf("visitless events after erasure: %d %v", n, err)
	}
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM events WHERE org_id = 1").Scan(&n); err != nil || n != 7 {
		t.Errorf("events after erasure: %d %v, want the 7 of the visits", n, err)
	}
	if got := samples(); !reflect.DeepEqual(got, want[:3]) {
		t.Errorf("samples after erasure: %+v", got)
	}
	// Erasing visit 6 by its visitor takes that group's samples of the visit's versions and the visitor's.
	if err := db.DeleteVisits(ctx, 1, 1, []uint64{6}, nil, []uint64{60}); err != nil {
		t.Fatal(err)
	}
	if got := samples(); len(got) != 0 {
		t.Errorf("samples after erasing visit 6: %+v (the group's versionless samples go with it)", got)
	}
}
