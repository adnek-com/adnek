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
	Active   bool // row policies hide other organizations' rows from this user
}

// RowPolicies probes the connection's user with row_policy_probe and, when ClickHouse accepts the custom settings,
// makes db's own reads (Activity, HasPropBefore) send their organization from then on. An error means the user can read
// nothing adnek can use: policies are in place, but ClickHouse refuses the settings they need, or they do not match
// adnek's.
func (db *DB) RowPolicies(ctx context.Context) (PolicyState, error) {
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
