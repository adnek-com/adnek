package retention

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/sites"
)

type memQueue struct {
	pending  map[uint32]sites.Site
	failures map[uint32]string
	queued   []sites.Site
	trash    map[uint32]time.Time // trashed sites by deletion time
}

func (q *memQueue) TryAdvisoryLock(context.Context, int64) (func(), bool, error) {
	return func() {}, true, nil
}
func (q *memQueue) RetentionDue(context.Context, time.Time) ([]sites.Site, error) { return nil, nil }
func (q *memQueue) MarkRetentionRan(context.Context, uint32, time.Time) error     { return nil }
func (q *memQueue) PendingSiteDeletions(context.Context) ([]sites.Site, error) {
	var out []sites.Site
	for _, s := range q.pending {
		out = append(out, s)
	}
	return out, nil
}
func (q *memQueue) FinishSiteDeletion(_ context.Context, s sites.Site, failure string) error {
	if failure == "" {
		delete(q.pending, s.ID)
	} else {
		q.failures[s.ID] = failure
	}
	return nil
}

// PurgeTrashedSites deletes the trashed sites as Postgres does: the trigger queues them.
func (q *memQueue) PurgeTrashedSites(_ context.Context, cutoff time.Time) ([]sites.Site, error) {
	var out []sites.Site
	for id, at := range q.trash {
		if at.Before(cutoff) {
			delete(q.trash, id)
			q.pending[id] = sites.Site{ID: id, OrgID: 1}
			out = append(out, q.pending[id])
		}
	}
	return out, nil
}
func (q *memQueue) QueueOrphanSites(_ context.Context, refs []sites.Site) (int, error) {
	q.queued = append(q.queued, refs...)
	for _, s := range refs {
		q.pending[s.ID] = s
	}
	return len(refs), nil
}

type memCH struct {
	down    bool
	downErr string // error text while down (default "clickhouse down")
	deleted []uint32
	sweeps  int
	orphans []sites.Site
}

func (c *memCH) DeleteEventsBefore(context.Context, uint32, uint32, time.Time) (uint64, error) {
	return 0, nil
}
func (c *memCH) DeleteSiteEvents(_ context.Context, _, siteID uint32) error {
	if c.down {
		return errors.New(cmp.Or(c.downErr, "clickhouse down"))
	}
	c.deleted = append(c.deleted, siteID)
	return nil
}
func (c *memCH) EventSites(context.Context) ([]sites.Site, error) { c.sweeps++; return c.orphans, nil }

// SEC-06: a deleted site stays queued while ClickHouse fails and is purged on a later run; the orphan sweep runs
// once a day.
func TestPurgeDeletedSites(t *testing.T) {
	q := &memQueue{pending: map[uint32]sites.Site{5: {ID: 5, OrgID: 1}}, failures: map[uint32]string{}}
	ch := &memCH{down: true, orphans: []sites.Site{{ID: 7, OrgID: 2}}}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	j := &Job{Store: q, Events: ch, Deletions: q, Purger: ch, Now: func() time.Time { return now }}
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(q.pending) != 2 || q.failures[5] == "" || ch.sweeps != 1 {
		t.Fatalf("after a failed run: pending %v, failures %v, sweeps %d", q.pending, q.failures, ch.sweeps)
	}
	ch.down, now = false, now.Add(time.Hour)
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(q.pending) != 0 || len(ch.deleted) != 2 || ch.sweeps != 1 {
		t.Fatalf("after recovery: pending %v, deleted %v, sweeps %d (daily)", q.pending, ch.deleted, ch.sweeps)
	}
	now = now.Add(24 * time.Hour)
	if _, err := j.RunOnce(t.Context()); err != nil || ch.sweeps != 2 {
		t.Fatalf("next day sweeps = %d, %v", ch.sweeps, err)
	}
}

// A long purge error is stored cut at 500 bytes on a character boundary: Postgres rejects invalid UTF-8 (ARCH-6).
func TestPurgeErrorCutOnCharacter(t *testing.T) {
	q := &memQueue{pending: map[uint32]sites.Site{5: {ID: 5, OrgID: 1}}, failures: map[uint32]string{}}
	ch := &memCH{down: true, downErr: strings.Repeat("a", 499) + "é and more"}
	j := &Job{Store: q, Events: ch, Deletions: q, Purger: ch, Now: time.Now}
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := q.failures[5]; got != strings.Repeat("a", 499) {
		t.Errorf("stored failure of %d bytes (valid UTF-8: %v), want the 499 bytes before the cut character", len(got), utf8.ValidString(got))
	}
}

// A site in the trash is deleted for good, with its events, once it has been there for sites.TrashRetention, not before.
func TestPurgeTrashedSites(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	q := &memQueue{pending: map[uint32]sites.Site{}, failures: map[uint32]string{},
		trash: map[uint32]time.Time{8: now.Add(-sites.TrashRetention - time.Hour), 9: now.Add(-sites.TrashRetention + time.Hour)}}
	ch := &memCH{}
	log := &auditLog{}
	j := &Job{Store: q, Events: ch, Deletions: q, Purger: ch, Now: func() time.Time { return now }, Audit: &audit.Writer{Store: log}}
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(ch.deleted) != 1 || ch.deleted[0] != 8 || len(q.trash) != 1 {
		t.Errorf("purged %v, still in the trash %v; want 8 purged, 9 kept", ch.deleted, q.trash)
	}
	// The purge is audited per site, by the system (the trash is the last chance to restore it).
	if len(log.got) != 1 || log.got[0].Action != "site.deleted" || log.got[0].SiteID != 8 || log.got[0].OrgID != 1 ||
		log.got[0].ActorType != audit.ActorSystem || log.got[0].Details["via"] != "trash" {
		t.Errorf("audit = %+v", log.got)
	}
}

type auditLog struct{ got []audit.Event }

func (a *auditLog) InsertAuditEvent(_ context.Context, e audit.Event) error {
	a.got = append(a.got, e)
	return nil
}
