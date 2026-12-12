//go:build integration

package postgres

import (
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
)

// TestAuditInstanceView: the instance-wide query reads every org plus instance-level rows, narrows to one org,
// and carries org names; the org query never does.
func TestAuditInstanceView(t *testing.T) {
	ctx, _, db := setup(t)
	orgA, _ := db.CreateOrg(ctx, "Acme")
	orgB, _ := db.CreateOrg(ctx, "Beta")
	now := time.Now().UTC()
	for _, org := range []any{orgA.ID, orgB.ID, nil} {
		if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (org_id, occurred_at, actor_type, actor_label, action, outcome)
			VALUES ($1, $2, 'cli', 'cli', 'member.added', 'success')`, org, now); err != nil {
			t.Fatal(err)
		}
	}
	list := func(f audit.Filter) []audit.Record {
		t.Helper()
		f.From, f.To, f.Limit = now.Add(-time.Hour), now.Add(time.Hour), 100
		recs, err := db.ListAuditEvents(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return recs
	}
	all := list(audit.Filter{AllOrgs: true})
	var names []string
	for _, r := range all {
		names = append(names, r.OrgName)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"", "Acme", "Beta"}) {
		t.Fatalf("instance view orgs = %q", names)
	}
	if b := list(audit.Filter{AllOrgs: true, OrgID: orgB.ID}); len(b) != 1 || b[0].OrgID != orgB.ID || b[0].OrgName != "Beta" {
		t.Fatalf("instance view of org B = %+v", b)
	}
	if a := list(audit.Filter{OrgID: orgA.ID}); len(a) != 1 || a[0].OrgID != orgA.ID {
		t.Fatalf("org A = %+v", a)
	}
	if none := list(audit.Filter{}); len(none) != 0 { // OrgID 0 without AllOrgs fails closed
		t.Fatalf("org 0 = %+v", none)
	}
	orgs, err := db.AuditOrgs(ctx)
	if err != nil || len(orgs) != 2 || orgs[0].Name != "Acme" || orgs[1].ID != orgB.ID {
		t.Fatalf("orgs = %+v, %v", orgs, err)
	}
}

// TestAuditRetention runs the maintenance job against old partitions: whole partitions past retention are dropped
// unless they hold gdpr.*/instance.* rows, which stay 36 months; one pod at a time.
func TestAuditRetention(t *testing.T) {
	ctx, _, db := setup(t)
	org, _ := db.CreateOrg(ctx, "Acme")
	month := func(y int, m time.Month) time.Time { return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC) }
	for _, m := range []time.Time{month(2020, 5), month(2020, 6), month(2022, 3), month(2022, 4), month(2022, 5)} {
		if _, err := db.Pool.Exec(ctx, `CREATE TABLE audit_events_`+m.Format("200601")+` PARTITION OF audit_events
			FOR VALUES FROM ('`+m.Format(time.DateOnly)+`') TO ('`+m.AddDate(0, 1, 0).Format(time.DateOnly)+`')`); err != nil {
			t.Fatal(err)
		}
	}
	add := func(at time.Time, action string) {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (org_id, occurred_at, actor_type, actor_label, action, outcome)
			VALUES ($1, $2, 'cli', 'cli', $3, 'success')`, org.ID, at, action); err != nil {
			t.Fatal(err)
		}
	}
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, time.UTC) }
	add(day(2020, 5, 20), "gdpr.deleted")        // partition ends before the 36-month cutoff: dropped
	add(day(2020, 6, 10), "gdpr.deleted")        // before the 36-month cutoff (2020-06-15): deleted
	add(day(2020, 6, 20), "gdpr.exported")       // kept
	add(day(2020, 6, 20), "member.added")        // deleted
	add(day(2022, 3, 10), "instance.setup")      // kept: its partition stays
	add(day(2022, 3, 10), "member.removed")      // deleted
	add(day(2022, 4, 10), "token.created")       // partition without long-kept rows: dropped
	add(day(2022, 5, 10), "auth.login")          // before the 13-month cutoff (2022-05-15): deleted
	add(day(2022, 5, 20), "auth.login")          // kept
	add(time.Now().UTC(), "member.role_changed") // kept

	// Another pod holds the lock: nothing happens.
	unlock, ok, err := db.TryAdvisoryLock(ctx, audit.LockKey)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	job := &audit.Job{Store: db, RetentionMonths: audit.DefaultRetentionMonths, Now: func() time.Time { return day(2023, 6, 15) }}
	if ran, err := job.RunOnce(ctx); ran || err != nil {
		t.Fatalf("locked run: ran=%v err=%v", ran, err)
	}
	unlock()
	for range 2 { // idempotent
		if ran, err := job.RunOnce(ctx); !ran || err != nil {
			t.Fatalf("run: ran=%v err=%v", ran, err)
		}
	}

	var parts []string
	rows, _ := db.Pool.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'audit_events'::regclass AND c.relname < 'audit_events_2023' ORDER BY 1`)
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		parts = append(parts, n)
	}
	if want := []string{"audit_events_202006", "audit_events_202203", "audit_events_202205"}; !slices.Equal(parts, want) {
		t.Errorf("partitions = %v, want %v", parts, want)
	}
	var left []string
	rows, _ = db.Pool.Query(ctx, `SELECT to_char(occurred_at, 'YYYY-MM-DD') || ' ' || action FROM audit_events ORDER BY occurred_at, action`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		left = append(left, s)
	}
	want := []string{"2020-06-20 gdpr.exported", "2022-03-10 instance.setup", "2022-05-20 auth.login"}
	if len(left) != 4 || !slices.Equal(left[:3], want) {
		t.Errorf("rows left = %v, want %v + today's", left, want)
	}
	// The partitions ahead still exist, so inserts keep working.
	add(time.Now().UTC().AddDate(0, 1, 0), "auth.login")
}
