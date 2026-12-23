//go:build integration

package postgres

import (
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
)

// TestAuditHashChain (IAM-7): concurrent request writes form one intact chain per org (and one for instance events
// written from an org request); the IP truncation and the retention purge keep it intact; a changed, deleted or
// newest-deleted event breaks it at that event; request work cannot move a chain head.
func TestAuditHashChain(t *testing.T) {
	sys, _, db := setup(t)
	org := func(name string) uint32 {
		o, err := db.CreateOrg(sys, name)
		if err != nil {
			t.Fatal(err)
		}
		return o.ID
	}
	verify := func(id uint32) audit.ChainStatus {
		t.Helper()
		st, err := db.VerifyAuditChain(sys, id)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	wantBreak := func(id uint32, seq int64, reason string) {
		t.Helper()
		if b := verify(id).Break; b == nil || b.Seq != seq || b.Reason != reason {
			t.Fatalf("org %d break = %+v, want seq %d %s", id, b, seq, reason)
		}
	}
	insert := func(id uint32, n int, ago time.Duration, action string) {
		t.Helper()
		for range n {
			if _, err := db.Pool.Exec(sys, `INSERT INTO audit_events (org_id, occurred_at, actor_type, action, outcome)
				VALUES ($1, now() - make_interval(secs => $2), 'cli', $3, 'success')`, id, ago.Seconds(), action); err != nil {
				t.Fatal(err)
			}
		}
	}

	a := org("Acme")
	scoped := authz.WithTenant(sys, a) // runs as adnek_app
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			e := audit.Event{OrgID: a, ActorType: audit.ActorUser, ActorID: int64(i), Action: "member.added", Outcome: audit.Success,
				IP: netip.MustParseAddr("192.0.2.77"), Details: map[string]any{"i": i, "nested": map[string]any{"z": 1, "a": "ü"}}}
			if i%4 == 0 {
				e.OrgID = 0 // instance-level, from an org-scoped request
			}
			if err := db.InsertAuditEvent(scoped, e); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if st := verify(a); st.Break != nil || st.Events != 15 || st.LastSeq != 15 || len(st.Head) != 32 {
		t.Fatalf("org chain = %+v", st)
	}
	if st := verify(0); st.Break != nil || st.Events != 5 {
		t.Fatalf("instance chain = %+v", st)
	}
	if _, err := db.TruncateAuditIPs(sys, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if st := verify(a); st.Break != nil {
		t.Fatalf("after IP truncation: %+v", st.Break)
	}
	if orgs, err := db.AuditChainOrgs(sys); err != nil || len(orgs) != 2 || orgs[0] != 0 || orgs[1] != a {
		t.Fatalf("chains = %v, %v", orgs, err)
	}

	// Request work may read its org's head but not move it.
	raw, err := db.Pool.Acquire(sys)
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(sys, raw.Conn(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(sys, "SELECT set_config('adnek.org_id', $1, true), set_config('role', 'adnek_app', true)", fmt.Sprint(a)); err != nil {
			return err
		}
		_, err := tx.Exec(sys, "UPDATE audit_chain_heads SET seq = 0")
		return err
	})
	raw.Release()
	if err == nil {
		t.Fatal("adnek_app moved a chain head")
	}

	altered := org("Altered")
	insert(altered, 3, 0, "member.added")
	if _, err := db.Pool.Exec(sys, `UPDATE audit_events SET actor_label = 'someone else' WHERE org_id = $1 AND seq = 2`, altered); err != nil {
		t.Fatal(err)
	}
	wantBreak(altered, 2, audit.BreakAltered)

	missing := org("Missing")
	insert(missing, 3, 0, "member.added")
	if _, err := db.Pool.Exec(sys, `DELETE FROM audit_events WHERE org_id = $1 AND seq = 2`, missing); err != nil {
		t.Fatal(err)
	}
	wantBreak(missing, 3, audit.BreakMissing)

	truncated := org("Truncated")
	insert(truncated, 3, 0, "member.added")
	if _, err := db.Pool.Exec(sys, `DELETE FROM audit_events WHERE org_id = $1 AND seq = 3`, truncated); err != nil {
		t.Fatal(err)
	}
	wantBreak(truncated, 3, audit.BreakTruncated)

	// The purge deletes the unkept event 2: a gap before its cutoff is no break, the events after it chain on.
	purged := org("Purged")
	insert(purged, 1, 3*time.Minute, "gdpr.export")
	insert(purged, 1, 2*time.Minute, "member.added")
	insert(purged, 1, time.Minute, "gdpr.export")
	if _, _, err := db.PurgeAuditEvents(sys, time.Now().Add(-30*time.Second), time.Now().AddDate(-3, 0, 0), audit.LongKept); err != nil {
		t.Fatal(err)
	}
	insert(purged, 1, 0, "member.added")
	if st := verify(purged); st.Break != nil || st.Events != 3 || st.LastSeq != 4 {
		t.Fatalf("after purge: %+v %+v", st, st.Break)
	}
	// A recorded purge does not excuse deleting an event newer than its cutoff.
	if _, err := db.Pool.Exec(sys, `DELETE FROM audit_events WHERE org_id = $1 AND seq = 4`, purged); err != nil {
		t.Fatal(err)
	}
	wantBreak(purged, 4, audit.BreakTruncated)

	// A purge run that removes nothing excuses nothing: neither the oldest events of a chain nor a gap after a
	// long-kept event older than the cutoff.
	head := org("Head")
	insert(head, 3, 0, "member.added")
	gap := org("Gap")
	insert(gap, 1, 3*time.Minute, "gdpr.export")
	insert(gap, 3, 0, "member.added")
	if _, _, err := db.PurgeAuditEvents(sys, time.Now().Add(-time.Minute), time.Now().AddDate(-3, 0, 0), audit.LongKept); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(sys, `DELETE FROM audit_events WHERE (org_id = $1 AND seq = 1) OR (org_id = $2 AND seq IN (2, 3))`, head, gap); err != nil {
		t.Fatal(err)
	}
	wantBreak(head, 2, audit.BreakMissing)
	wantBreak(gap, 4, audit.BreakMissing)

	// Deleting a kept event among purged ones leaves no gap above purged_seq, but one event more is missing than
	// the purge removed.
	kept := org("Kept")
	insert(kept, 1, 3*time.Minute, "member.added")
	insert(kept, 1, 2*time.Minute, "gdpr.export")
	insert(kept, 1, time.Minute, "member.added")
	if _, _, err := db.PurgeAuditEvents(sys, time.Now().Add(-30*time.Second), time.Now().AddDate(-3, 0, 0), audit.LongKept); err != nil {
		t.Fatal(err)
	}
	insert(kept, 1, 0, "member.added")
	if st := verify(kept); st.Break != nil {
		t.Fatalf("kept after purge: %+v", st.Break)
	}
	if _, err := db.Pool.Exec(sys, `DELETE FROM audit_events WHERE org_id = $1 AND seq = 2`, kept); err != nil {
		t.Fatal(err)
	}
	wantBreak(kept, 4, audit.BreakMissing)
}
