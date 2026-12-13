//go:build integration

package postgres

import (
	"database/sql"
	"encoding/json"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// TestCrossSiteMigration applies 00070 and 00071 to data the previous release wrote: an org with one site group (and a
// group funnel), an org with two site groups, an org without any, and checks the org setting, the includes, the audit
// entries, the groups and funnels made from site groups, the automatic groups (only from two websites or apps on), the
// read-only old tables, writes of a pod of the previous release during the rolling update, and the store methods on top.
func TestCrossSiteMigration(t *testing.T) {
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
	if _, err := p.UpTo(ctx, 63); err != nil {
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
	site := func(org int64, name, domain, tz string, features string) int64 {
		return id(`INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features) VALUES ($1, $2, $3, $4, 'USD', 'website', $5)
			RETURNING id`, org, name, domain, tz, features)
	}
	group := func(org int64, name string, cookieless, consented, userIDs bool, members ...int64) int64 {
		g := id(`INSERT INTO site_groups (org_id, name, share_cookieless, share_consented, share_user_ids, controller_confirmed_at)
			VALUES ($1, $2, $3, $4, $5, '2026-11-01T10:00:00Z') RETURNING id`, org, name, cookieless, consented, userIDs)
		for _, m := range members {
			exec(`INSERT INTO site_group_members (site_id, org_id, group_id) VALUES ($1, $2, $3)`, m, org, g)
		}
		return g
	}

	// The previous release's data.
	acme := id(`INSERT INTO orgs (name) VALUES ('Acme') RETURNING id`)
	blog := site(acme, "Blog", "blog.acme.example", "Europe/Berlin", "{behavior,internal_search}")
	shop := site(acme, "Shop", "shop.acme.example", "UTC", "{ecommerce,funnels}")
	other := site(acme, "Other", "other.acme.example", "UTC", "{behavior}")
	exec(`UPDATE sites SET allowed_hosts = '{www.shop.acme.example}' WHERE id = $1`, shop)
	acmeGroup := group(acme, "Acme brands", true, false, true, blog, shop)
	goal := id(`INSERT INTO goals (org_id, site_id, name, match_type, match_value) VALUES ($1, $2, 'Bought', 'path_starts_with', '/thanks')
		RETURNING id`, acme, shop)
	exec(`INSERT INTO group_funnels (org_id, group_id, name, steps, window_days) VALUES ($1, $2, 'Blog to shop', $3, 14)`, acme, acmeGroup,
		`[{"site_id":`+itoa64(blog)+`,"path":"/blog/","label":"Read"},{"site_id":`+itoa64(shop)+`,"goal_id":`+itoa64(goal)+`},{"site_id":`+itoa64(blog)+`},{"site_id":`+itoa64(shop)+`,"path":"cart"}]`)

	multi := id(`INSERT INTO orgs (name) VALUES ('Agency') RETURNING id`)
	m1, m2 := site(multi, "M1", "m1.example", "UTC", "{behavior}"), site(multi, "M2", "m2.example", "UTC", "{app,insights}")
	m3, m4 := site(multi, "M3", "m3.example", "UTC", "{behavior}"), site(multi, "M4", "m4.example", "UTC", "{behavior}")
	g1 := group(multi, "Client A", true, true, true, m1, m2)
	group(multi, "Client B", true, false, false, m3, m4)
	exec(`INSERT INTO group_funnels (org_id, group_id, name, steps) VALUES ($1, $2, 'A funnel', $3)`, multi, g1,
		`[{"site_id":`+itoa64(m1)+`},{"site_id":`+itoa64(m2)+`}]`)

	plain := id(`INSERT INTO orgs (name) VALUES ('Plain') RETURNING id`)
	solo := site(plain, "Solo", "solo.example", "Asia/Tokyo", "{behavior}")
	empty := id(`INSERT INTO orgs (name) VALUES ('Empty') RETURNING id`)
	kept := id(`INSERT INTO orgs (name) VALUES ('Kept') RETURNING id`)
	site(kept, "Only", "only.example", "UTC", "{behavior}")

	// 00070 gives every org its automatic group; 00071 keeps it only from two websites or apps on, or when something
	// saved refers to it.
	if _, err := p.UpTo(ctx, 70); err != nil {
		t.Fatal(err)
	}
	allIDs := func() map[int64]int64 {
		t.Helper()
		rows, err := sqlDB.QueryContext(ctx, `SELECT org_id, id FROM sites WHERE all_sites`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		m := map[int64]int64{}
		for rows.Next() {
			var o, i int64
			if err := rows.Scan(&o, &i); err != nil {
				t.Fatal(err)
			}
			m[o] = i
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	before := allIDs()
	if len(before) != 5 {
		t.Fatalf("00070: automatic groups %v, want one per org", before)
	}
	exec(`INSERT INTO annotations (org_id, site_id, day, note, visibility) VALUES ($1, $2, '2026-12-01', 'Launch', 'org')`, kept, before[kept])
	if err := Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	if after := allIDs(); len(after) != 3 || after[acme] != before[acme] || after[multi] != before[multi] || after[kept] != before[kept] {
		t.Errorf("00071: automatic groups %v (before %v), want Acme's, Agency's and the one an annotation refers to", after, before)
	}
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. The org setting and the includes.
	cs := func(org int64) sites.OrgCrossSite {
		t.Helper()
		v, err := db.OrgCrossSite(ctx, uint32(org))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := cs(acme); v.CrossSiteVisitors != (sites.CrossSiteVisitors{Cookieless: true, UserIDs: true}) || v.ConfirmedAt == nil ||
		!v.ConfirmedAt.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("one site group: %+v", v)
	}
	for _, org := range []int64{multi, plain, empty} {
		if v := cs(org); v.Any() || v.ConfirmedAt != nil {
			t.Errorf("org %d: setting %+v, want off", org, v)
		}
	}
	include := func(s int64) bool {
		t.Helper()
		var b bool
		if err := sqlDB.QueryRowContext(ctx, `SELECT cross_site FROM sites WHERE id = $1`, s).Scan(&b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	for s, want := range map[int64]bool{blog: true, shop: true, other: false, m1: true, m3: true, solo: true} {
		if include(s) != want {
			t.Errorf("site %d: cross_site = %v, want %v", s, !want, want)
		}
	}

	// Audit entries.
	var review, migrated int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE action = 'cross_site.migration_needs_review' AND org_id = $1),
		count(*) FILTER (WHERE action = 'cross_site.migrated' AND org_id = $2) FROM audit_events`, multi, acme).Scan(&review, &migrated); err != nil {
		t.Fatal(err)
	}
	if review != 2 || migrated != 1 {
		t.Errorf("audit: %d needs_review (want 2), %d migrated (want 1)", review, migrated)
	}

	// 2. Groups and funnels from site groups.
	groupOf := func(org int64, name string) int64 {
		t.Helper()
		var g int64
		err := sqlDB.QueryRowContext(ctx, `SELECT id FROM sites WHERE org_id = $1 AND name = $2 AND kind = 'group' AND NOT all_sites`, org, name).Scan(&g)
		if err != nil {
			t.Fatalf("group %q: %v", name, err)
		}
		return g
	}
	ag := groupOf(acme, "Acme brands")
	members, err := db.GroupsByIDs(ctx, []uint32{uint32(ag)})
	if err != nil || !slices.Equal(members[uint32(ag)], []uint32{uint32(blog), uint32(shop)}) {
		t.Errorf("Acme brands members = %v, %v", members, err)
	}
	list, err := db.SitesByIDs(ctx, []uint32{uint32(ag), uint32(groupOf(multi, "Client A"))})
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	if s := list[0]; s.Timezone != "Europe/Berlin" || s.Currency != "USD" || s.CrossSite ||
		!slices.Equal(s.FeatureList(), []string{"ecommerce", "funnels", "behavior", "internal_search"}) {
		t.Errorf("Acme brands = %+v %v", s, s.FeatureList())
	}
	if f := list[1].FeatureList(); slices.Contains(f, "app") || !slices.Contains(f, "funnels") || !slices.Contains(f, "insights") {
		t.Errorf("Client A features = %v", f)
	}
	var none int
	if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM sites WHERE org_id = $1 AND name = 'Client B'`, multi).Scan(&none); err != nil || none != 0 {
		t.Errorf("a site group without funnels became a group: %d %v", none, err)
	}
	funnels, err := db.ListFunnelsBySite(ctx, uint32(acme), uint32(ag))
	if err != nil || len(funnels) != 1 {
		t.Fatalf("funnels = %+v, %v", funnels, err)
	}
	f := funnels[0]
	want := []sites.FunnelStep{
		{Type: sites.MatchPathStartsWith, Value: "/blog/", Label: "Read", SiteID: uint32(blog)},
		{Type: sites.StepGoal, Value: itoa64(goal), SiteID: uint32(shop)},
		{Type: sites.MatchPathStartsWith, Value: "/", SiteID: uint32(blog)},
		{Type: sites.MatchPathStartsWith, Value: "/cart", SiteID: uint32(shop)},
	}
	gotSteps, _ := json.Marshal(f.Steps)
	wantSteps, _ := json.Marshal(want)
	if f.Name != "Blog to shop" || f.Mode != sites.FunnelAcrossVisits || f.WindowSeconds != 14*86400 || string(gotSteps) != string(wantSteps) {
		t.Errorf("funnel = %+v\n steps %s\n want  %s", f, gotSteps, wantSteps)
	}
	if err := f.Validate(); err != nil {
		t.Errorf("a migrated funnel must be valid: %v", err)
	}
	if mf, err := db.ListFunnelsBySite(ctx, uint32(multi), uint32(groupOf(multi, "Client A"))); err != nil || len(mf) != 1 || mf[0].WindowSeconds != 7*86400 {
		t.Errorf("Client A funnels = %+v, %v", mf, err)
	}

	// 3. The automatic groups.
	all := func(org int64) sites.Site {
		t.Helper()
		l, err := db.ListSitesByOrg(ctx, uint32(org))
		if err != nil {
			t.Fatal(err)
		}
		var found []sites.Site
		for _, s := range l {
			if s.All {
				found = append(found, s)
			}
		}
		if len(found) != 1 {
			t.Fatalf("org %d: %d automatic groups", org, len(found))
		}
		return found[0]
	}
	for org, tz := range map[int64]string{acme: "Europe/Berlin", multi: "UTC"} {
		if a := all(org); a.Kind != sites.KindGroup || a.Name != sites.AllGroupName || a.Timezone != tz || a.Domain != "" {
			t.Errorf("org %d automatic group = %+v", org, a)
		}
	}
	allAcme := all(acme)
	m, err := db.Groups(ctx, uint32(acme))
	if err != nil || !slices.Equal(m[allAcme.ID], []uint32{uint32(blog), uint32(shop), uint32(other)}) {
		t.Errorf("Acme groups = %v, %v (the automatic group has every website and app)", m, err)
	}
	// A new org: its first website is its first site, the second creates the automatic group.
	newOrg, err := db.CreateOrg(ctx, "Later")
	if err != nil {
		t.Fatal(err)
	}
	listOf := func(org uint32) []sites.Site {
		t.Helper()
		l, err := db.ListSitesByOrg(ctx, org)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	if l := listOf(newOrg.ID); len(l) != 0 {
		t.Errorf("a new org has sites: %+v", l)
	}
	first, err := db.CreateSite(ctx, newOrg.ID, "First", "first.example", "America/New_York", "JPY")
	if err != nil {
		t.Fatal(err)
	}
	if l := listOf(newOrg.ID); len(l) != 1 || l[0].ID != first.ID || first.All || !first.CrossSite {
		t.Errorf("after the first website: %+v, website %+v", l, first)
	}
	second, err := db.CreateSite(ctx, newOrg.ID, "Second", "second.example", "Europe/Paris", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if a := all(int64(newOrg.ID)); a.Timezone != "America/New_York" || a.Currency != "JPY" || a.ID <= second.ID {
		t.Errorf("after the second website: automatic group %+v (zone and currency of the first website, created after the second)", a)
	}
	if m, err := db.Groups(ctx, newOrg.ID); err != nil || !slices.Equal(m[all(int64(newOrg.ID)).ID], []uint32{first.ID, second.ID}) {
		t.Errorf("new org groups = %v, %v", m, err)
	}
	if _, err := db.CreateSite(ctx, newOrg.ID, "Third", "third.example", "UTC", "EUR"); err != nil {
		t.Fatal(err)
	}
	all(int64(newOrg.ID)) // still exactly one
	// Plain lost its group in 00071 and gets it back with its second website.
	if _, err := db.CreateSite(ctx, uint32(plain), "Duo", "duo.example", "UTC", "EUR"); err != nil {
		t.Fatal(err)
	}
	if a := all(plain); a.Timezone != "Asia/Tokyo" {
		t.Errorf("Plain's automatic group = %+v", a)
	}

	// Two first websites at once (concurrent transactions): the second waits for the first and creates the group.
	race, err := db.CreateOrg(ctx, "Race")
	if err != nil {
		t.Fatal(err)
	}
	tx1, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx1.ExecContext(ctx, `INSERT INTO sites (org_id, name, domain, timezone, currency) VALUES ($1, 'R1', 'r1.example', 'UTC', 'EUR')`, race.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := sqlDB.ExecContext(ctx, `INSERT INTO sites (org_id, name, domain, timezone, currency) VALUES ($1, 'R2', 'r2.example', 'UTC', 'EUR')`, race.ID)
		done <- err
	}()
	time.Sleep(300 * time.Millisecond) // the second insert waits on the org's lock
	if err := tx1.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	all(int64(race.ID))

	// Old tables: read-only, deletes still cascade.
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO site_groups (org_id, name, controller_confirmed_at) VALUES ($1, 'New', now())`, acme); err == nil {
		t.Error("site_groups must be read-only")
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE site_groups SET name = 'x' WHERE id = $1`, acmeGroup); err == nil {
		t.Error("site_groups must be read-only for updates")
	}
	if err := db.DeleteSite(ctx, uint32(multi), uint32(m4)); err != nil {
		t.Errorf("deleting a former member: %v", err)
	}

	// Rolling update: the previous release creates and updates sites without the new columns.
	old := id(`INSERT INTO sites (org_id, name, domain, profile, modules) VALUES ($1, 'Old pod', 'old.example', 'website', '{behavior}') RETURNING id`, acme)
	exec(`UPDATE sites SET name = 'Old pod 2', modules = '{behavior,search}' WHERE id = $1`, old)
	if !include(old) {
		t.Error("a site an old pod creates is included by default")
	}

	// Store: registry, setting, hosts, former group ids.
	reg, err := db.ListRegistrySites(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ident := map[uint32]*sites.CrossSiteIdentity{}
	for _, s := range reg {
		ident[s.ID] = s.Identity
		if s.Kind == sites.KindGroup {
			t.Errorf("registry lists group %d", s.ID)
		}
	}
	if i := ident[uint32(blog)]; i == nil || i.OrgID != uint32(acme) || !i.Cookieless || i.Consented || i.Timezone != "Europe/Berlin" || ident[uint32(shop)] != i {
		t.Errorf("blog identity = %+v", i)
	}
	if ident[uint32(other)] != nil || ident[uint32(m1)] != nil || ident[uint32(solo)] != nil {
		t.Error("sites not included, or of orgs with the setting off, must not share identity")
	}
	v, err := db.SetOrgCrossSite(ctx, uint32(acme), sites.CrossSiteVisitors{Consented: true}, false, 0)
	if err != nil || v.ConfirmedAt == nil || v.Cookieless || !v.Consented {
		t.Errorf("set without confirmation = %+v, %v (keeps the old confirmation)", v, err)
	}
	if v, err = db.SetOrgCrossSite(ctx, uint32(acme), sites.CrossSiteVisitors{Consented: true}, true, 0); err != nil || v.ConfirmedAt == nil ||
		!v.ConfirmedAt.After(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("confirm = %+v, %v", v, err)
	}
	hosts, err := db.CrossSiteHosts(ctx, uint32(acme))
	if err != nil || !slices.Equal(hosts, []string{"blog.acme.example", "shop.acme.example", "www.shop.acme.example", "old.example"}) {
		t.Errorf("hosts = %v, %v", hosts, err)
	}
	if n, err := db.MaxSiteGroupID(ctx); err != nil || n < 3 {
		t.Errorf("max site group id = %d, %v (GDPR lookups of former group hashes)", n, err)
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ownSites leaves out the automatic groups (orgs with two or more websites or apps have one, 00071).
func ownSites(list []sites.Site) []sites.Site {
	return slices.DeleteFunc(list, func(s sites.Site) bool { return s.All })
}
