//go:build integration

package semantic_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationApps checks app analytics on a real ClickHouse: installs are passive, the app counters and crash-free
// shares agree between raw events and the visits table, exceptions are passive (every visit here is a bounce), and an exception group reads its latest stack sample.
func TestIntegrationApps(t *testing.T) {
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

	const fp = "0123456789abcdef"
	day := time.Now().UTC().AddDate(0, 0, -10).Truncate(24 * time.Hour).Add(10 * time.Hour) // within semantic.ExceptionDays
	ev := func(session uint64, sec int, typ, version, platform string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(session)*time.Hour + time.Duration(sec)*time.Second),
			EventID: uuid.New(), SessionID: session, VisitorID: session, Type: typ, Path: "/", URL: "app://com.example.shop/",
			EntryPath: "/", AppVersion: version, Platform: platform, NetworkType: map[string]string{"ios": "wifi", "android": "cellular"}[platform],
			SDK: map[string]string{"ios": "ios/0.1.1", "android": "android/0.1.0"}[platform]}
	}
	exc := func(e event.Event, fatal, msg, stack string) event.Event {
		e.Name, e.Stack = "StateError", stack
		e.Props = map[string]string{event.PropFingerprint: fp, event.PropFatal: fatal, event.PropMessage: msg}
		return e
	}
	if err := db.WriteEvents(ctx, []event.Event{
		// Visit 1 (1.0, ios): install, a screen and a crash.
		ev(1, 0, event.TypeAppInstall, "1.0", "ios"),
		ev(1, 1, event.TypePageview, "1.0", "ios"),
		exc(ev(1, 5, event.TypeException, "1.0", "ios"), "1", "old", "#0 pay (pay.dart:1:1)"),
		// Visit 2 (1.1, android): a screen and a handled exception of the same group, later and with a newer stack.
		ev(2, 0, event.TypePageview, "1.1", "android"),
		exc(ev(2, 9, event.TypeException, "1.1", "android"), "0", "latest", "#0 pay (pay.dart:2:2)"),
		// Visit 3 (1.1, android): an update and one screen: still a bounce (installs and updates are passive).
		ev(3, 0, event.TypeAppUpdate, "1.1", "android"),
		ev(3, 1, event.TypePageview, "1.1", "android"),
	}); err != nil {
		t.Fatal(err)
	}

	eng := func(cat *semantic.Catalog) *semantic.Engine { return semantic.NewEngine(db.Conn, cat, 10*time.Second) }
	scope := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}}
	run := func(cat *semantic.Catalog, metrics []string, dims ...string) [][]any {
		t.Helper()
		res, err := eng(cat).Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: day.Format(time.DateOnly), To: day.Format(time.DateOnly),
			Metrics: metrics, Dimensions: dims, Sort: sortBy(dims)})
		if err != nil {
			t.Fatal(err)
		}
		return res.Rows
	}
	metrics := []string{"visits", "installs", "updates", "crash_free_visits", "crash_free_visitors", "bounce_rate"}
	for name, cat := range map[string]*semantic.Catalog{"sessions table": semantic.DefaultCatalog(), "raw": semantic.DefaultCatalog().RawOnly()} {
		if got, want := run(cat, metrics), [][]any{{uint64(3), uint64(1), uint64(1), 66.7, 66.7, 100.0}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: totals = %v, want %v", name, got, want)
		}
		if got, want := run(cat, []string{"visits", "crashes", "crash_free_visits"}, "app_version", "platform"),
			[][]any{{"1.0", "ios", uint64(1), uint64(1), 0.0}, {"1.1", "android", uint64(2), uint64(0), 100.0}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: by version = %v, want %v", name, got, want)
		}
	}
	// network_type is per action (ClickHouse 00032).
	if got, want := run(semantic.DefaultCatalog(), []string{"visitors", "pageviews"}, "network_type"),
		[][]any{{"cellular", uint64(2), uint64(2)}, {"wifi", uint64(1), uint64(1)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("by network = %v, want %v", got, want)
	}
	// sdk likewise (ClickHouse 00033); a query run with a Cost adds what ClickHouse read.
	cctx, cost := semantic.WithCost(ctx)
	res, err := eng(semantic.DefaultCatalog()).Run(cctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: day.Format(time.DateOnly),
		To: day.Format(time.DateOnly), Metrics: []string{"visits", "pageviews"}, Dimensions: []string{"sdk"}, Sort: sortBy([]string{"sdk"})})
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]any{{"android/0.1.0", uint64(2), uint64(2)}, {"ios/0.1.1", uint64(1), uint64(1)}}; !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("by sdk = %v, want %v", res.Rows, want)
	}
	if rows, bytes := cost.Read(); rows < 7 || bytes == 0 {
		t.Errorf("cost = %d rows, %d bytes; want the 7 events read", rows, bytes)
	}
	// Exceptions and crashes count per action (event mode), next to the crash-free shares of event rows.
	if got, want := run(semantic.DefaultCatalog(), []string{"exceptions", "crashes", "crash_free_visits"}), [][]any{{uint64(2), uint64(1), 66.7}}; !reflect.DeepEqual(got, want) {
		t.Errorf("exception totals = %v, want %v", got, want)
	}
	if got, want := run(semantic.DefaultCatalog(), []string{"exceptions", "crashes", "visitors"}, "exception_fingerprint", "exception_type"),
		[][]any{{fp, "StateError", uint64(2), uint64(1), uint64(2)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %v, want %v", got, want)
	}
	// A group's pages: under the group filter per-page visitors and visits are those with the error there (no pageview rows).
	res, err = eng(semantic.DefaultCatalog()).Run(ctx, scope, semantic.Query{SiteIDs: []uint32{1}, From: day.Format(time.DateOnly),
		To: day.Format(time.DateOnly), Metrics: []string{"exceptions", "visitors", "visits", "exception_visitors"}, Dimensions: []string{"page"},
		Filters: []semantic.Filter{{Dimension: "exception_fingerprint", Op: "eq", Values: []string{fp}}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]any{{"/", uint64(2), uint64(2), uint64(2), uint64(2)}}; !reflect.DeepEqual(res.Rows, want) {
		t.Errorf("group pages = %v, want %v", res.Rows, want)
	}

	// An exception of the group older than semantic.ExceptionDays is not read (first_seen stays).
	old := exc(ev(4, 0, event.TypeException, "0.9", "ios"), "1", "ancient", "")
	old.Timestamp = day.AddDate(0, 0, -semantic.ExceptionDays-1)
	if err := db.WriteEvents(ctx, []event.Event{old}); err != nil {
		t.Fatal(err)
	}
	g, err := eng(semantic.DefaultCatalog()).Exception(ctx, 1, 1, fp)
	if err != nil {
		t.Fatal(err)
	}
	want := semantic.ExceptionGroup{Fingerprint: fp, Type: "StateError", Message: "latest", Fatal: false, Stack: "#0 pay (pay.dart:2:2)",
		AppVersion: "1.1", FirstSeen: day.Add(time.Hour + 5*time.Second), LastSeen: day.Add(2*time.Hour + 9*time.Second),
		Release: "1.1", Events: 2, FirstRelease: "1.0", LastRelease: "1.1", State: "open"}
	if !reflect.DeepEqual(*g, want) {
		t.Errorf("exception group = %+v, want %+v", *g, want)
	}
	if _, err := eng(semantic.DefaultCatalog()).Exception(ctx, 2, 1, fp); !errors.Is(err, semantic.ErrExceptionNotFound) {
		t.Errorf("other org: %v", err)
	}

	// Retention removes the stack samples with the events.
	if _, err := db.DeleteEventsBefore(ctx, 1, 1, day.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n uint64
	if err := db.Conn.QueryRow(ctx, "SELECT count() FROM app_exception_stacks").Scan(&n); err != nil || n != 0 {
		t.Errorf("stack samples after retention: %d, %v", n, err)
	}
}

func sortBy(dims []string) []semantic.Sort {
	var s []semantic.Sort
	for _, d := range dims {
		s = append(s, semantic.Sort{Field: d})
	}
	return s
}
