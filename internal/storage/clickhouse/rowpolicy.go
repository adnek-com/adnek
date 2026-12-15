package clickhouse

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	ch "github.com/ClickHouse/clickhouse-go/v2"
)

// Row policies (docs/configuration.md "Row policies", deploy/compose/clickhouse-reader.xml) are the database's second
// line of tenant isolation behind the org_id and site_id filters adnek compiles into its SQL: every table of adnek's read
// user shows only the rows of the organization (and sites, embed subject) a query names in the custom settings
// SQL_adnek_*. The semantic engine sends them with each query (semantic.Engine.UseRowPolicies, the same names); the
// direct reads below add the organization. The user of ADNEK_CLICKHOUSE_URL (inserts, migrations, rollups, deletions,
// exports) has no policies.

// probeOrg is the organization of row_policy_probe's only row (ClickHouse migration 00034): no real one.
const probeOrg = "4294967295"

// PolicyState is what RowPolicies found out about the connection's user.
type PolicyState struct {
	Settings bool // ClickHouse accepts adnek's custom settings (custom_settings_prefixes includes SQL_)
	Active   bool // row policies hide other organizations' rows of row_policy_probe from this user
	// Open lists the tables with an org_id that show this user a row without an organization named, or a row of
	// another organization than the one named: a policy is missing there, or a permissive one lets rows through.
	Open []string
}

// RowPolicies probes the connection's user with row_policy_probe and, when ClickHouse accepts the custom settings,
// makes db's own reads (Activity, HasPropBefore) send their organization from then on. Then it checks every table with
// an org_id (PolicyState.Open). An error means the user can read nothing adnek can use: policies are in place, but
// ClickHouse refuses the settings they need, or they do not match adnek's.
func (db *DB) RowPolicies(ctx context.Context) (PolicyState, error) {
	st, err := db.probe(ctx)
	if err != nil || !st.Active {
		return st, err
	}
	st.Open, err = db.openTables(ctx) // Active: ClickHouse accepts the settings
	return st, err
}

// openTables returns the tables with an org_id that show a row without an organization named, or a row
// of another organization than the probe's. Both reads stop at the first row and filter on org_id, the first column of
// every table's sorting key: under a working policy ClickHouse skips every part by its index. An empty table passes;
// row_policy_probe has the row that checks a fresh install.
func (db *DB) openTables(ctx context.Context) ([]string, error) {
	var tables []struct {
		Name string `ch:"table"`
	}
	if err := db.Conn.Select(ctx, &tables, "SELECT c.table AS table FROM system.columns c JOIN system.tables t ON t.database = c.database AND t.name = c.table"+
		" WHERE c.database = currentDatabase() AND c.name = 'org_id' AND t.engine NOT LIKE '%View' ORDER BY c.table"); err != nil {
		return nil, fmt.Errorf("row policy check: %w", err)
	}
	named := ch.Context(ctx, ch.WithSettings(tenantSettings(nil, probeOrg, nil)))
	visible := func(ctx context.Context, sql string) (bool, error) {
		rows, err := db.Conn.Query(ctx, sql)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		return rows.Next(), rows.Err()
	}
	var open []string
	for _, tb := range tables {
		t := tb.Name
		from := " FROM `" + strings.ReplaceAll(t, "`", "\\`") + "`"
		leak, err := visible(ctx, "SELECT 1"+from+" LIMIT 1")
		if err == nil && !leak {
			leak, err = visible(named, "SELECT 1"+from+" WHERE org_id != "+probeOrg+" LIMIT 1")
		}
		if err != nil {
			return nil, fmt.Errorf("row policy check of %s: %w", t, err)
		}
		if leak {
			open = append(open, t)
		}
	}
	return open, nil
}

// probe reads row_policy_probe without and with the probe's organization named.
func (db *DB) probe(ctx context.Context) (PolicyState, error) {
	count := func(ctx context.Context) (n uint64, err error) {
		return n, db.Conn.QueryRow(ctx, "SELECT count() FROM row_policy_probe").Scan(&n)
	}
	plain, err := count(ctx)
	if err != nil {
		return PolicyState{}, fmt.Errorf("row policy probe: %w", err)
	}
	named, err := count(ch.Context(ctx, ch.WithSettings(tenantSettings(nil, probeOrg, nil))))
	var ex *ch.Exception
	switch {
	case errors.As(err, &ex) && ex.Code == 115 && plain == 0: // UNKNOWN_SETTING
		return PolicyState{Active: true}, errors.New("row policies hide every organization, but ClickHouse refuses adnek's custom settings: " +
			"add SQL_ to custom_settings_prefixes in the server configuration")
	case errors.As(err, &ex) && ex.Code == 115:
		return PolicyState{}, nil
	case err != nil:
		return PolicyState{}, fmt.Errorf("row policy probe: %w", err)
	case named != 1:
		return PolicyState{Settings: true, Active: plain == 0}, errors.New("row policies hide rows of the organization a query names: " +
			"they do not match adnek's (deploy/compose/clickhouse-reader.xml)")
	}
	db.tenant = true
	return PolicyState{Settings: true, Active: plain == 0}, nil
}

// tenantSettings adds the custom settings of org (and sites; nil: every site) to s, a new map if nil.
func tenantSettings(s ch.Settings, org string, sites []uint32) ch.Settings {
	if s == nil {
		s = ch.Settings{}
	}
	ids := make([]string, len(sites))
	for i, id := range sites {
		ids[i] = strconv.FormatUint(uint64(id), 10)
	}
	s["SQL_adnek_org"] = ch.CustomSetting{Value: org}
	s["SQL_adnek_sites"] = ch.CustomSetting{Value: strings.Join(ids, ",")}
	return s
}

// withTenant adds org's (and sites') settings to s once RowPolicies found that ClickHouse accepts them.
func (db *DB) withTenant(s ch.Settings, orgID uint32, sites []uint32) ch.Settings {
	if !db.tenant {
		return s
	}
	return tenantSettings(s, strconv.FormatUint(uint64(orgID), 10), sites)
}
