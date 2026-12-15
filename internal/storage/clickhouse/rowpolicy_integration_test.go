//go:build integration

package clickhouse

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
)

// rowPolicyServer starts ClickHouse with the read user of deploy/compose, SQL access management for the main user and
// the extra server configuration conf (config.d; "" for none), migrates it and returns the main user's URL and DB.
func rowPolicyServer(t *testing.T, conf string) (string, *DB) {
	t.Helper()
	ctx := t.Context()
	files := []testcontainers.ContainerFile{{HostFilePath: "../../../deploy/compose/clickhouse-reader.xml",
		ContainerFilePath: "/etc/clickhouse-server/users.d/adnek-reader.xml", FileMode: 0o644}}
	if conf != "" {
		p := filepath.Join(t.TempDir(), "conf.xml")
		if err := os.WriteFile(p, []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, testcontainers.ContainerFile{HostFilePath: p, ContainerFilePath: "/etc/clickhouse-server/config.d/test.xml", FileMode: 0o644})
	}
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"),
		testcontainers.WithEnv(map[string]string{"ADNEK_READER_PASSWORD": "reader", "CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT": "1"}),
		testcontainers.WithFiles(files...))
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
	return url, db
}

func openAs(t *testing.T, url, user string) *DB {
	t.Helper()
	db, err := Open(t.Context(), strings.Replace(url, "//adnek:adnek@", "//"+user+"@", 1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// The start check finds row policies that only look in place: a table without one, a permissive extra one, settings
// ClickHouse refuses. The policies are the SQL statements of docs/configuration.md, "Row policies".
func TestIntegrationRowPolicyGaps(t *testing.T) {
	ctx := t.Context()
	url, db := rowPolicyServer(t, "")
	if err := db.WriteEvents(ctx, []event.Event{{OrgID: 1, SiteID: 1, Timestamp: time.Now().UTC(), EventID: uuid.New(),
		SessionID: 1, VisitorID: 1, Type: event.TypePageview, Path: "/", URL: "https://example.com/"}}); err != nil {
		t.Fatal(err)
	}
	if st, err := openAs(t, url, "adnek_reader:reader").RowPolicies(ctx); err != nil || !reflect.DeepEqual(st, PolicyState{Settings: true, Active: true}) {
		t.Fatalf("read user of deploy/compose: %+v, %v", st, err)
	}

	doc, err := os.ReadFile("../../../docs/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	_, block, _ := strings.Cut(string(doc), "```sql\nCREATE ROW POLICY")
	block, _, _ = strings.Cut("CREATE ROW POLICY"+block, "```")
	var stmts []string
	for s := range strings.SplitSeq(block, ";") {
		if s = strings.TrimSpace(s); s != "" {
			stmts = append(stmts, strings.Replace(s, "TO adnek_reader", "TO adnek_sql", 1))
		}
	}
	if len(stmts) < 3 {
		t.Fatalf("row policy statements of docs/configuration.md: %q", stmts)
	}
	exec := func(sql string) {
		t.Helper()
		if err := db.Conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("CREATE USER adnek_sql IDENTIFIED BY 'sql'")
	exec("GRANT SELECT ON adnek.* TO adnek_sql")
	var events string
	for _, s := range stmts {
		if strings.Contains(s, "ON adnek.events ") {
			events = s // typed by hand, and forgotten
			continue
		}
		exec(s)
	}
	sqlUser := openAs(t, url, "adnek_sql:sql")
	check := func(name string, want []string) {
		t.Helper()
		st, err := sqlUser.RowPolicies(ctx)
		if err != nil || !st.Settings || !st.Active || !reflect.DeepEqual(st.Open, want) {
			t.Errorf("%s: %+v, %v; want open %v", name, st, err, want)
		}
	}
	check("events without a policy", []string{"events"})
	exec(events)
	check("every statement of the docs", nil)
	// Permissive policies add rows: this one hides everything without a tenant, but shows every organization with one.
	exec("CREATE ROW POLICY adnek_extra ON adnek.events FOR SELECT USING getSettingOrDefault('SQL_adnek_org', '') != '' TO adnek_sql")
	check("permissive extra policy", []string{"events"})

	// Policies in place, but the server refuses the custom settings (UNKNOWN_SETTING): the read user can use nothing.
	url, db = rowPolicyServer(t, "<clickhouse><custom_settings_prefixes>OTHER_</custom_settings_prefixes></clickhouse>")
	st, err := openAs(t, url, "adnek_reader:reader").RowPolicies(ctx)
	if err == nil || !strings.Contains(err.Error(), "custom_settings_prefixes") || !reflect.DeepEqual(st, PolicyState{Active: true}) {
		t.Errorf("settings refused, policies in place: %+v, %v", st, err)
	}
	if st, err := db.RowPolicies(ctx); err != nil || !reflect.DeepEqual(st, PolicyState{}) {
		t.Errorf("settings refused, no policies: %+v, %v", st, err)
	}
}
