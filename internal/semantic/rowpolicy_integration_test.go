//go:build integration

package semantic_test

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// The row policies of deploy/compose/clickhouse-reader.xml (docs/configuration.md "Row policies"): the read user sees
// only the organization, sites and embed subject a query names; the engine names them for every query and gives the
// same results as the main user, which has no policies (inserts, rollups, migrations).
func TestIntegrationRowPolicies(t *testing.T) {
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

	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-72 * time.Hour) // closed: the rollup computes it
	var events []event.Event
	ev := func(org, site uint32, session uint64, min int, typ, path, subject string) {
		e := event.Event{OrgID: org, SiteID: site, Timestamp: day.Add(10*time.Hour + time.Duration(min)*time.Minute), EventID: uuid.New(),
			SessionID: session, VisitorID: session, Type: typ, Path: path, URL: "https://example.com" + path, Channel: "direct", Country: "DE"}
		if typ == event.TypeEvent {
			e.Name = "report_viewed"
		}
		if subject != "" {
			e.Props = map[string]string{"srv_customer": subject}
		}
		events = append(events, e)
	}
	// Org 1, site 1: customer a in visits 1 and 2, b in visit 3, visit 4 without one; site 2; org 2.
	for s, sub := range map[uint64]string{1: "a", 2: "a", 3: "b", 4: ""} {
		ev(1, 1, s, 0, event.TypePageview, "/", "")
		ev(1, 1, s, 1, event.TypeEvent, "/", sub)
		ev(1, 1, s, 2, event.TypePageview, fmt.Sprintf("/p%d", s), "")
	}
	ev(1, 2, 20, 0, event.TypePageview, "/site2", "")
	ev(2, 1, 30, 0, event.TypePageview, "/org2", "a")
	if err := db.WriteEvents(ctx, events); err != nil {
		t.Fatal(err)
	}

	reader, err := clickhouse.Open(ctx, strings.Replace(url, "//adnek:adnek@", "//adnek_reader:reader@", 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	// Before the probe the reader's own reads send no organization: the policies hide everything.
	if act, err := reader.Activity(ctx, 1); err != nil || len(act) != 0 {
		t.Errorf("activity before the probe = %v, %v; want nothing", act, err)
	}
	if st, err := db.RowPolicies(ctx); err != nil || !reflect.DeepEqual(st, clickhouse.PolicyState{Settings: true}) {
		t.Errorf("main user: %+v, %v; want settings and no policies", st, err)
	}
	if st, err := reader.RowPolicies(ctx); err != nil || !reflect.DeepEqual(st, clickhouse.PolicyState{Settings: true, Active: true}) {
		t.Fatalf("read user: %+v, %v; want active policies", st, err)
	}
	if act, err := reader.Activity(ctx, 1); err != nil || len(act) != 2 {
		t.Errorf("org 1 activity = %v, %v; want sites 1 and 2", act, err)
	}

	// Raw SQL without an org filter, as a buggy query would read: the settings decide.
	raw := func(sql string, settings map[string]string) []string {
		t.Helper()
		s := ch.Settings{}
		for k, v := range settings {
			s["SQL_adnek_"+k] = ch.CustomSetting{Value: v}
		}
		rows, err := reader.Conn.Query(ch.Context(ctx, ch.WithSettings(s)), sql)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			out = append(out, v)
		}
		slices.Sort(out)
		return out
	}
	const tenants = "SELECT DISTINCT concat(toString(org_id), '/', toString(site_id)) FROM "
	const subjects = "SELECT DISTINCT props['srv_customer'] FROM events"
	for name, c := range map[string]struct {
		sql      string
		settings map[string]string
		want     []string
	}{
		"no tenant":               {tenants + "events", nil, nil},
		"no tenant, visits":       {tenants + "visits", nil, nil},
		"org 1":                   {tenants + "events", map[string]string{"org": "1"}, []string{"1/1", "1/2"}},
		"org 1, visits":           {tenants + "visits", map[string]string{"org": "1"}, []string{"1/1", "1/2"}},
		"org 2":                   {tenants + "events", map[string]string{"org": "2"}, []string{"2/1"}},
		"org 1, site 2":           {tenants + "events", map[string]string{"org": "1", "sites": "2"}, []string{"1/2"}},
		"org 1, sites 1 and 2":    {tenants + "visits", map[string]string{"org": "1", "sites": "1,2"}, []string{"1/1", "1/2"}},
		"site of another org":     {tenants + "events", map[string]string{"org": "2", "sites": "2"}, nil},
		"subject a":               {subjects, map[string]string{"org": "1", "subject_key": "srv_customer", "subject": "a"}, []string{"", "a"}},
		"subject b":               {subjects, map[string]string{"org": "1", "subject_key": "srv_customer", "subject": "b"}, []string{"", "b"}},
		"visits with a subject":   {tenants + "visits", map[string]string{"org": "1", "subject_key": "srv_customer", "subject": "a"}, []string{"1/1", "1/2"}},
		"event_days, subject":     {tenants + "event_days", map[string]string{"org": "1", "subject_key": "srv_customer", "subject": "a"}, nil},
		"event_days, no subject":  {tenants + "event_days", map[string]string{"org": "1"}, []string{"1/1", "1/2"}},
		"other subject's org row": {subjects, map[string]string{"org": "2", "subject_key": "srv_customer", "subject": "b"}, nil},
	} {
		if got := raw(c.sql, c.settings); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}

	// Every table with an org_id has a policy in the file (a new table needs one).
	var file struct {
		Tables []struct{ XMLName xml.Name } `xml:",any"`
	}
	b, err := os.ReadFile("../../deploy/compose/clickhouse-reader.xml")
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(policies(b), &file); err != nil {
		t.Fatal(err)
	}
	var covered []string
	for _, tb := range file.Tables {
		covered = append(covered, tb.XMLName.Local)
	}
	rows, err := db.Conn.Query(ctx, "SELECT table FROM system.columns c JOIN system.tables t ON t.database = c.database AND t.name = c.table"+
		" WHERE c.database = 'adnek' AND c.name = 'org_id' AND t.engine NOT LIKE '%View' ORDER BY table")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var tb string
		if err := rows.Scan(&tb); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(covered, tb) {
			t.Errorf("table %s has no row policy in deploy/compose/clickhouse-reader.xml", tb)
		}
	}
	rows.Close()

	// The engine over the read user names its tenant in every query: the same results as over the main user.
	main := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng := semantic.NewEngine(reader.Conn, semantic.DefaultCatalog(), 10*time.Second)
	eng.UseRowPolicies(true)
	d := day.Format(time.DateOnly)
	both := semantic.Scope{OrgID: 1, SiteIDs: []uint32{1, 2}}
	embed := func(dim, value string) semantic.Scope {
		return semantic.Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &semantic.RowFilter{Dimension: dim, Value: value}}
	}
	q := func(sites []uint32, metrics []string, dims ...string) semantic.Query {
		return semantic.Query{SiteIDs: sites, From: d, To: d, Timezone: "UTC", Metrics: metrics, Dimensions: dims, Totals: true}
	}
	for name, c := range map[string]struct {
		s    semantic.Scope
		q    semantic.Query
		want string // the main user's result, as a check of the fixture
	}{
		"visits by page":  {both, q([]uint32{1, 2}, []string{"visits", "pageviews"}, "page"), ""},
		"visits per site": {both, q([]uint32{1, 2}, []string{"visits", "bounce_rate"}), "[[5 20]]"},
		"compared": {both, func() semantic.Query {
			x := q([]uint32{1}, []string{"visits"})
			x.CompareFrom, x.CompareTo = d, d
			return x
		}(), ""},
		"event-level subject":                {embed("props.srv_customer", "a"), q([]uint32{1}, []string{"visits", "events"}), "[[2 2]]"},
		"event-level subject by page":        {embed("props.srv_customer", "a"), q([]uint32{1}, []string{"visits", "events"}, "page"), ""},
		"event-level subject, visit metrics": {embed("props.srv_customer", "a"), q([]uint32{1}, []string{"visits", "pageviews", "bounce_rate", "avg_visit_duration"}), ""},
		"visit-level subject":                {embed("visit_props.srv_customer", "a"), q([]uint32{1}, []string{"visits", "pageviews"}), "[[2 4]]"},
		"visit-level subject by page":        {embed("visit_props.srv_customer", "a"), q([]uint32{1}, []string{"visits", "pageviews"}, "page"), ""},
		"visit-level subject, bounces":       {embed("visit_props.srv_customer", "b"), q([]uint32{1}, []string{"visits", "bounce_rate"}), "[[1 0]]"},
	} {
		want, err := main.Run(ctx, c.s, c.q)
		if err != nil {
			t.Fatalf("%s, main user: %v", name, err)
		}
		if c.want != "" && fmt.Sprint(want.Rows) != c.want {
			t.Errorf("%s, main user: %v, want %s", name, want.Rows, c.want)
		}
		got, err := eng.Run(ctx, c.s, c.q)
		if err != nil {
			t.Fatalf("%s, read user: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: read user %+v, main user %+v", name, got, want)
		}
	}
	vlMain, _ := semantic.NewVisitLog(main, nil)
	vl, _ := semantic.NewVisitLog(eng, nil)
	want, err := vlMain.Visits(ctx, 1, 1, semantic.VisitsQuery{From: d, To: d})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := vl.Visits(ctx, 1, 1, semantic.VisitsQuery{From: d, To: d}); err != nil || len(got.Visits) != 4 || len(got.Visits) != len(want.Visits) {
		t.Errorf("visits log, read user: %v, %v; main user %d visits", got, err, len(want.Visits))
	}

	// Paths without a tenant fail loudly on the read user instead of reading nothing; maintenance runs as the main user.
	if _, err := eng.RefreshRollups(ctx, time.Now()); !errors.Is(err, semantic.ErrNoTenant) {
		t.Errorf("rollups over the read user: %v, want ErrNoTenant", err)
	}
	if n, err := main.RefreshRollups(ctx, time.Now()); err != nil || n == 0 {
		t.Errorf("rollups over the main user: %d days, %v", n, err)
	}
	if res, err := eng.Run(ctx, both, q([]uint32{1, 2}, []string{"visits"})); err != nil || fmt.Sprint(res.Rows) != "[[5]]" {
		t.Errorf("visits from the rollup, read user: %v, %v", res, err)
	}

	// MCP's per-query limits (semantic.WithQueryLimits): max_bytes_to_read stops a query; both settings reach ClickHouse.
	_, err = eng.Run(semantic.WithQueryLimits(ctx, 1, 0), both, q([]uint32{1, 2}, []string{"visits"}, "page"))
	if !errors.Is(err, semantic.ErrQueryLimit) || !errors.Is(err, semantic.ErrInvalidQuery) {
		t.Errorf("query over max_bytes_to_read: %v", err)
	}
	if _, err := eng.Run(semantic.WithQueryLimits(ctx, 123456789, 3*time.Second), both, q([]uint32{1, 2}, []string{"pageviews"}, "page")); err != nil {
		t.Fatal(err)
	}
	if err := db.Conn.Exec(ctx, "SYSTEM FLUSH LOGS"); err != nil {
		t.Fatal(err)
	}
	var exec, org, sites string
	if err := db.Conn.QueryRow(ctx, "SELECT Settings['max_execution_time'], Settings['SQL_adnek_org'], Settings['SQL_adnek_sites'] FROM system.query_log"+
		" WHERE user = 'adnek_reader' AND type = 'QueryFinish' AND Settings['max_bytes_to_read'] = '123456789' LIMIT 1").Scan(&exec, &org, &sites); err != nil {
		t.Fatal(err)
	}
	if exec != "3" || org != "'1'" || sites != "'1,2'" { // custom settings are logged quoted
		t.Errorf("settings of a limited query: max_execution_time %q, org %q, sites %q", exec, org, sites)
	}
}

// policies returns the <adnek> element of the read user's databases in the users file b.
func policies(b []byte) []byte {
	s := string(b)
	i := strings.Index(s, "<databases>")
	j := strings.Index(s, "</databases>")
	if i < 0 || j < i {
		return nil
	}
	return []byte(s[i+len("<databases>") : j])
}
