//go:build integration

package ingest_test

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/enrich"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/ingest"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

type kinds map[uint32]string

func (k kinds) Lookup(_ context.Context, id uint32) (sites.Site, bool) {
	return sites.Site{ID: id, OrgID: 1, Kind: k[id]}, k[id] != ""
}

// TestIntegrationExceptionVisits runs exceptions of an app and of a website through the worker into ClickHouse and
// reads them through the semantic layer: app crashes join or open visits (a crash sent with the next launch, alone,
// still makes its launch a crashed visit), so crash-free visits and visitors and the breakdowns by app version and
// platform hold; website exceptions never open a visit (visitless without one) and add no visit.
func TestIntegrationExceptionVisits(t *testing.T) {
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
	enr, err := enrich.New("")
	if err != nil {
		t.Fatal(err)
	}
	w := ingest.NewWorker(db, session.NewMemory(30*time.Minute, 0), enr, slog.New(slog.NewTextHandler(io.Discard, nil))).
		VerifyOrgs(kinds{1: sites.KindApp, 2: sites.KindWebsite})
	handle := func(batch ...event.Raw) {
		t.Helper()
		commit, err := w.Handle(ctx, batch)
		if err != nil {
			t.Fatal(err)
		}
		if err := commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	app := func(vid uint64, at time.Time, typ, version string, fatal bool) event.Raw {
		r := event.Raw{EventID: uuid.New(), OrgID: 1, SiteID: 1, Timestamp: at, Type: typ, URL: "app://com.example.shop/home",
			VisitorID: vid, App: &event.App{Version: version, Platform: "ios", OS: "iOS"}}
		if typ == event.TypeException {
			r.Name, r.Props = "SIGSEGV", map[string]string{event.PropFatal: "0", event.PropMessage: "boom"}
			if fatal {
				r.Props[event.PropFatal] = "1"
			}
		}
		return r
	}
	web := func(vid uint64, at time.Time, typ string) event.Raw {
		r := event.Raw{EventID: uuid.New(), OrgID: 1, SiteID: 2, Timestamp: at, Type: typ, URL: "https://shop.example/",
			UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36", VisitorID: vid}
		if typ == event.TypeException {
			r.Name, r.Props = "TypeError", map[string]string{event.PropMessage: "x is undefined", event.PropSource: "browser"}
		}
		return r
	}
	handle( // launch 1 of visitor 1 crashes in its visit; visitor 2 does not crash
		app(1, t0, event.TypePageview, "1.0", false), app(1, t0.Add(time.Minute), event.TypeException, "1.0", true),
		app(2, t0, event.TypePageview, "1.0", false),
		web(3, t0, event.TypeException), // no visit: visitless
	)
	handle(app(1, t0.Add(3*time.Hour), event.TypeException, "1.1", true)) // a crash sent with the next launch, alone
	handle(app(1, t0.Add(6*time.Hour), event.TypePageview, "1.1", false),
		web(3, t0.Add(2*time.Hour), event.TypePageview), web(3, t0.Add(2*time.Hour+time.Minute), event.TypeException))

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), time.Minute)
	run := func(site uint32, metrics []string, dims ...string) [][]any {
		t.Helper()
		res, err := eng.Run(ctx, semantic.Scope{OrgID: 1, SiteIDs: []uint32{site}}, semantic.Query{SiteIDs: []uint32{site},
			From: "2026-12-10", To: "2026-12-10", Metrics: metrics, Dimensions: dims})
		if err != nil {
			t.Fatal(err)
		}
		return res.Rows
	}
	// App: 4 visits (visitor 1: three launches, two crashed, one of them only the crash; visitor 2: one), 1 of 2
	// visitors crash-free.
	if got, want := run(1, []string{"visits", "exceptions", "crashes", "crash_free_visits", "crash_free_visitors"}),
		[][]any{{uint64(4), uint64(2), uint64(2), 50.0, 50.0}}; !reflect.DeepEqual(got, want) {
		t.Errorf("app = %v, want %v", got, want)
	}
	if got, want := run(1, []string{"crashes"}, "app_version", "platform"),
		[][]any{{"1.0", "ios", uint64(1)}, {"1.1", "ios", uint64(1)}}; len(got) != 2 || !reflect.DeepEqual(got, want) && !reflect.DeepEqual([][]any{got[1], got[0]}, want) {
		t.Errorf("app by version = %v, want %v", got, want)
	}
	// Website: one visit, both exceptions counted, the first one visitless.
	if got, want := run(2, []string{"visits", "exceptions"}), [][]any{{uint64(1), uint64(2)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("website = %v, want %v", got, want)
	}
	var visitless uint64
	if err := db.Conn.QueryRow(ctx, "SELECT countIf(session_id = 0) FROM events WHERE site_id = 2 AND type = 'exception'").Scan(&visitless); err != nil || visitless != 1 {
		t.Errorf("visitless website exceptions = %d %v, want 1", visitless, err)
	}
}
