//go:build integration

package semantic_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationRowFilterMixedVisits: an embed scope's subject never sees another subject's actions or visit
// attributes, also when both subjects' actions share a visit: backend events chained into one visitor (no ip and ua) or
// two people behind one address and browser. Such a visit belongs to nobody, in event and in session mode, filtered on
// props.srv_* and on visit_props.srv_*.
func TestIntegrationRowFilterMixedVisits(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"),
		testcontainers.WithEnv(map[string]string{"ADNEK_READER_PASSWORD": "reader"}),
		testcontainers.WithFiles(testcontainers.ContainerFile{HostFilePath: "../../deploy/compose/clickhouse-reader.xml",
			ContainerFilePath: "/etc/clickhouse-server/users.d/adnek-reader.xml", FileMode: 0o644}))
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
	reader, err := clickhouse.Open(ctx, strings.Replace(url, "//adnek:adnek@", "//adnek_reader:reader@", 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	day := time.Date(2026, 2, 3, 10, 0, 0, 0, time.UTC)
	ev := func(session uint64, sec int, typ, name, country, sub string) event.Event {
		e := event.Event{OrgID: 1, SiteID: 1, Timestamp: day.Add(time.Duration(session)*time.Hour + time.Duration(sec)*time.Second),
			EventID: uuid.New(), SessionID: session, VisitorID: session, Type: typ, Name: name, Path: "/" + name,
			URL: "https://app.example/" + name, EntryPath: "/", Country: country}
		if sub != "" {
			e.Props = map[string]string{"srv_customer_id": sub}
		}
		return e
	}
	if err := db.WriteEvents(ctx, []event.Event{
		// Visit 1: backend events of both subjects chained into one visitor (the backend's own address).
		ev(1, 0, event.TypeEvent, "a_chained", "FR", "A"),
		ev(1, 10, event.TypeEvent, "b_chained", "FR", "B"),
		// Visit 2: two people behind one address and browser; B's pageview starts the visit (its country).
		ev(2, 0, event.TypePageview, "b_page", "IT", ""),
		ev(2, 5, event.TypeEvent, "b_collided", "IT", "B"),
		ev(2, 10, event.TypeEvent, "a_collided", "IT", "A"),
		// Visit 3: A alone, with a pageview of the browser. Visit 4: B alone.
		ev(3, 0, event.TypePageview, "a_page", "DE", ""),
		ev(3, 10, event.TypeEvent, "a_only", "DE", "A"),
		ev(4, 0, event.TypeEvent, "b_only", "US", "B"),
	}); err != nil {
		t.Fatal(err)
	}

	// The main user and the read user under its row policies, which hide the events of other subjects (and so cannot
	// tell a shared visit from the subject's own).
	policies := semantic.NewEngine(reader.Conn, semantic.DefaultCatalog(), 10*time.Second)
	policies.UseRowPolicies(true)
	for user, e := range map[string]*semantic.Engine{"main user": semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second), "read user": policies} {
		run := func(dim, sub string, metrics []string, dims ...string) [][]any {
			t.Helper()
			s := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &semantic.RowFilter{Dimension: dim, Value: sub}}
			res, err := e.Run(ctx, s, semantic.Query{SiteIDs: []uint32{1}, From: "2026-02-03", To: "2026-02-03",
				Metrics: metrics, Dimensions: dims, Sort: []semantic.Sort{{Field: dims[0]}}})
			if err != nil {
				t.Fatalf("%s: %s=%s %v by %v: %v", user, dim, sub, metrics, dims, err)
			}
			return res.Rows
		}
		values := func(rows [][]any) []string {
			var out []string
			for _, r := range rows {
				out = append(out, fmt.Sprint(r[0]))
			}
			return out
		}
		for _, dim := range []string{"props.srv_customer_id", "visit_props.srv_customer_id"} {
			for sub, want := range map[string]struct{ names, countries []string }{
				"A": {names: []string{"a_only"}, countries: []string{"DE"}},
				"B": {names: []string{"b_only"}, countries: []string{"US"}},
			} {
				// Event mode: actions by name, and the visit attributes of those actions.
				names := slices.DeleteFunc(values(run(dim, sub, []string{"events"}, "event_name")), func(n string) bool { return n == "" })
				if !slices.Equal(names, want.names) {
					t.Errorf("%s: %s=%s: events %v, want %v", user, dim, sub, names, want.names)
				}
				if got := values(run(dim, sub, []string{"events"}, "country")); !slices.Equal(got, want.countries) {
					t.Errorf("%s: %s=%s: event countries %v, want %v", user, dim, sub, got, want.countries)
				}
				// A breakdown by the trusted property itself never shows another subject.
				for _, by := range []string{"props.srv_customer_id", "visit_props.srv_customer_id"} {
					for _, metrics := range [][]string{{"events"}, {"visits"}, {"visits", "bounce_rate"}} {
						if by == "props.srv_customer_id" && slices.Contains(metrics, "bounce_rate") {
							continue // per-action dimension: not combinable with visit-level metrics
						}
						for _, v := range values(run(dim, sub, metrics, by)) {
							if v != sub && v != "" {
								t.Errorf("%s: %s=%s: %v by %s shows %q", user, dim, sub, metrics, by, v)
							}
						}
					}
				}
				// Session mode: the visits and their attributes.
				if got := values(run(dim, sub, []string{"visits", "bounce_rate"}, "country")); !slices.Equal(got, want.countries) {
					t.Errorf("%s: %s=%s: visit countries %v, want %v", user, dim, sub, got, want.countries)
				}
			}
		}
	}
}
