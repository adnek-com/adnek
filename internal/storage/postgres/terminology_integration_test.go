//go:build integration

package postgres

import (
	"database/sql"
	"io/fs"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestTerminologyMigration applies 00062 and 00063 to data the previous release wrote (sites with profiles and
// modules, a roll-up with members, saved filters on the channels website and own_network) and checks the new
// columns, the group, the rewritten filters, and that writes of a pod of the previous release still work during the
// rolling update (sync trigger, site_rollups view).
func TestTerminologyMigration(t *testing.T) {
	ctx := authz.System(t.Context())
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	fsys, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 61); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := sqlDB.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}

	// The previous release's data.
	org := id(`INSERT INTO orgs (name, default_site_profile) VALUES ('Sprona', 'shop') RETURNING id`)
	shop := id(`INSERT INTO sites (org_id, name, domain, profile, modules) VALUES ($1, 'Shop', 'shop.example',
		'shop', '{ecommerce,funnels,search,insights}') RETURNING id`, org)
	blog := id(`INSERT INTO sites (org_id, name, domain, profile, modules) VALUES ($1, 'Blog', 'blog.example',
		'website', '{behavior,search}') RETURNING id`, org)
	app := id(`INSERT INTO sites (org_id, name, domain, profile, modules) VALUES ($1, 'App', 'com.example.app',
		'app', '{app,funnels,search}') RETURNING id`, org)
	rollup := id(`INSERT INTO sites (org_id, name, domain, rollup) VALUES ($1, 'All web', '', true) RETURNING id`, org)
	exec(`INSERT INTO site_rollups (org_id, rollup_id, site_id) VALUES ($1, $2, $3), ($1, $2, $4)`, org, rollup, shop, blog)
	filters := map[string]string{ // old -> new
		"channel==website": "channel==other_websites",
		"channel==search,channel==website;country==DE":     "channel==search,channel==other_websites;country==DE",
		"channel!=own_network;channel!=website":            "channel!=own_websites;channel!=other_websites",
		"channel=@website":                                 "channel=@website", // substring: left alone
		"referrer_host==website":                           "referrer_host==website",
		"channel==websites":                                "channel==websites",
		"device_type==mobile;channel==own_network":         "device_type==mobile;channel==own_websites",
		"channel==own_network,channel==website,channel==x": "channel==own_websites,channel==other_websites,channel==x",
	}
	seg := map[string]int64{}
	for old := range filters {
		seg[old] = id(`INSERT INTO segments (org_id, site_id, name, filter, visibility) VALUES ($1, $2, $3, $3, 'org') RETURNING id`,
			org, shop, old)
	}
	alert := id(`INSERT INTO alerts (org_id, site_id, name, metric, filter, period, condition, threshold)
		VALUES ($1, $2, 'Referrals', 'visits', 'channel==website', 'day', 'below', 10) RETURNING id`, org, shop)
	dash := id(`INSERT INTO dashboards (org_id, site_id, name, visibility) VALUES ($1, $2, 'Main', 'org') RETURNING id`, org, shop)
	share := id(`INSERT INTO dashboard_shares (org_id, dashboard_id, site_id, token_hash, token_hint, period, compare, filter)
		VALUES ($1, $2, $3, 'h', 'x', '7d', 'off', 'channel==own_network') RETURNING id`, org, dash, shop)
	report := id(`INSERT INTO custom_reports (org_id, site_id, name, definition, visibility)
		VALUES ($1, $2, 'Referrals', '{"metrics":["visits"],"dimensions":["channel"],"filter":"channel==website"}', 'org') RETURNING id`, org, shop)
	plain := id(`INSERT INTO custom_reports (org_id, site_id, name, definition, visibility)
		VALUES ($1, $2, 'No filter', '{"metrics":["visits"]}', 'org') RETURNING id`, org, shop)

	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	list, err := db.ListSitesByOrg(ctx, uint32(org))
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]struct {
		kind     string
		features []string
	}{
		shop:   {sites.KindWebsite, []string{"ecommerce", "funnels", "internal_search", "insights"}},
		blog:   {sites.KindWebsite, []string{"behavior", "internal_search"}},
		app:    {sites.KindApp, []string{"funnels", "internal_search", "app"}},
		rollup: {sites.KindGroup, []string{"behavior", "internal_search", "insights"}},
	}
	for _, s := range list {
		if s.All { // the automatic group (00070)
			continue
		}
		w := want[int64(s.ID)]
		if s.Kind != w.kind || !slices.Equal(s.FeatureList(), w.features) {
			t.Errorf("site %s: kind %q features %v, want %q %v", s.Name, s.Kind, s.FeatureList(), w.kind, w.features)
		}
	}
	if len(list) != 5 {
		t.Errorf("sites = %d, want 4 and the automatic group", len(list))
	}
	groups, err := db.GroupsByIDs(ctx, []uint32{uint32(rollup), uint32(shop)})
	if err != nil || len(groups) != 1 || !slices.Equal(groups[uint32(rollup)], []uint32{uint32(shop), uint32(blog)}) {
		t.Errorf("group members = %v, %v", groups, err)
	}
	tracked, err := db.ListTrackedSitesWithPrivacy(ctx)
	if err != nil || slices.ContainsFunc(tracked, func(s sites.Site) bool { return s.ID == uint32(rollup) }) || len(tracked) != 3 {
		t.Errorf("tracked sites = %d (group listed: %v), %v", len(tracked), err, tracked)
	}

	// Saved filters.
	text := func(q string, args ...any) string {
		t.Helper()
		var s string
		if err := sqlDB.QueryRowContext(ctx, q, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return s
	}
	for old, w := range filters {
		if got := text(`SELECT filter FROM segments WHERE id = $1`, seg[old]); got != w {
			t.Errorf("segment %q -> %q, want %q", old, got, w)
		}
	}
	if got := text(`SELECT filter FROM alerts WHERE id = $1`, alert); got != "channel==other_websites" {
		t.Errorf("alert filter = %q", got)
	}
	if got := text(`SELECT filter FROM dashboard_shares WHERE id = $1`, share); got != "channel==own_websites" {
		t.Errorf("share filter = %q", got)
	}
	if got := text(`SELECT definition->>'filter' FROM custom_reports WHERE id = $1`, report); got != "channel==other_websites" {
		t.Errorf("report filter = %q", got)
	}
	if got := text(`SELECT definition::text FROM custom_reports WHERE id = $1`, plain); got != `{"metrics": ["visits"]}` {
		t.Errorf("report without filter = %s", got)
	}

	// Rolling update: a pod of the previous release creates a site and a roll-up and changes modules; a new pod
	// changes features. Both column sets stay in step.
	old := id(`INSERT INTO sites (org_id, name, domain, profile, modules) VALUES ($1, 'Old pod', 'old.example',
		'app', '{app,search}') RETURNING id`, org)
	oldRollup := id(`INSERT INTO sites (org_id, name, domain, rollup) VALUES ($1, 'Old roll-up', '', true) RETURNING id`, org)
	exec(`INSERT INTO site_rollups (org_id, rollup_id, site_id) VALUES ($1, $2, $3), ($1, $2, $4)`, org, oldRollup, shop, old)
	exec(`UPDATE sites SET modules = '{ecommerce,search}' WHERE id = $1`, blog)
	if got := text(`SELECT kind || ' ' || features::text FROM sites WHERE id = $1`, old); got != "app {app,internal_search}" {
		t.Errorf("old pod site = %s", got)
	}
	if got := text(`SELECT kind FROM sites WHERE id = $1`, oldRollup); got != "group" {
		t.Errorf("old pod roll-up kind = %s", got)
	}
	if n := id(`SELECT count(*) FROM group_sites WHERE group_id = $1`, oldRollup); n != 2 {
		t.Errorf("old pod roll-up members in group_sites = %d", n)
	}
	if got := text(`SELECT features::text FROM sites WHERE id = $1`, blog); got != "{ecommerce,internal_search}" {
		t.Errorf("old pod modules -> features = %s", got)
	}
	s := list[slices.IndexFunc(list, func(s sites.Site) bool { return s.ID == uint32(shop) })]
	if err := s.SetFeatures([]string{"behavior", "internal_search"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateSite(ctx, uint32(org), s); err != nil {
		t.Fatal(err)
	}
	if got := text(`SELECT profile || ' ' || modules::text || ' ' || rollup::text FROM sites WHERE id = $1`, shop); got != "shop {behavior,search} false" {
		t.Errorf("new pod features -> old columns = %s", got)
	}
	ng := sites.Site{OrgID: uint32(org), Kind: sites.KindGroup, Name: "New group", Timezone: "UTC", Currency: "EUR"}
	_ = ng.ApplyPreset("")
	g, err := db.CreateGroup(ctx, ng, []uint32{uint32(shop), uint32(app)})
	if err != nil {
		t.Fatal(err)
	}
	if got := text(`SELECT kind || ' ' || rollup::text || ' ' || features::text FROM sites WHERE id = $1`, g); got != "group true {funnels,behavior,internal_search,insights}" {
		t.Errorf("new group = %s", got)
	}
	if n := id(`SELECT count(*) FROM site_rollups WHERE rollup_id = $1`, g); n != 2 {
		t.Errorf("new group members seen by old pods = %d", n)
	}
	if _, err := db.CreateGroup(ctx, sites.Site{OrgID: uint32(org), Name: "Nested", Timezone: "UTC", Currency: "EUR"}, []uint32{uint32(shop), g}); err == nil {
		t.Error("a group accepted as a member")
	}
}
