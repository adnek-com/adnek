package audit

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeStore struct {
	locked     bool
	partitions int
	cutoff     time.Time
	events     []Event
	err        error
	purges     [][2]time.Time
	keep       []string
}

func (f *fakeStore) TryAdvisoryLock(context.Context, int64) (func(), bool, error) {
	return func() {}, !f.locked, nil
}
func (f *fakeStore) EnsureAuditPartitions(context.Context) error { f.partitions++; return nil }
func (f *fakeStore) TruncateAuditIPs(_ context.Context, cutoff time.Time) (int64, error) {
	f.cutoff = cutoff
	return 1, nil
}
func (f *fakeStore) PurgeAuditEvents(_ context.Context, cutoff, longCutoff time.Time, keep []string) (int, int64, error) {
	f.purges = append(f.purges, [2]time.Time{cutoff, longCutoff})
	f.keep = keep
	return 0, 0, nil
}
func (f *fakeStore) InsertAuditEvent(_ context.Context, e Event) error {
	f.events = append(f.events, e)
	return f.err
}

func TestJob(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	f := &fakeStore{}
	j := &Job{Store: f, Now: func() time.Time { return now }}
	if ran, err := j.RunOnce(context.Background()); !ran || err != nil || f.partitions != 1 || !f.cutoff.Equal(now.Add(-30*24*time.Hour)) {
		t.Fatalf("ran=%v err=%v partitions=%d cutoff=%v", ran, err, f.partitions, f.cutoff)
	}
	f.locked = true // another pod holds the lock
	if ran, err := j.RunOnce(context.Background()); ran || err != nil || f.partitions != 1 {
		t.Fatalf("locked: ran=%v err=%v partitions=%d", ran, err, f.partitions)
	}
	if len(f.purges) != 0 {
		t.Fatalf("RetentionMonths 0 must keep everything, purged %v", f.purges)
	}

	// 13 months by default; gdpr.* and instance.* at least 36 months.
	f.locked, j.RetentionMonths = false, DefaultRetentionMonths
	if _, err := j.RunOnce(context.Background()); err != nil || len(f.purges) != 1 {
		t.Fatalf("purge: err=%v purges=%v", err, f.purges)
	}
	if c := f.purges[0]; !c[0].Equal(time.Date(2025, 11, 10, 0, 0, 0, 0, time.UTC)) || !c[1].Equal(time.Date(2023, 12, 10, 0, 0, 0, 0, time.UTC)) ||
		len(f.keep) != 2 || f.keep[0] != "gdpr." {
		t.Fatalf("cutoffs = %v keep %v", c, f.keep)
	}
	// A retention longer than 36 months applies to the long-kept actions too.
	if _, long := Cutoffs(now, 60); !long.Equal(time.Date(2021, 12, 10, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("long cutoff for 60 months = %v", long)
	}
}

func TestWriter(t *testing.T) {
	f := &fakeStore{err: errors.New("db down")}
	w := &Writer{Store: f}
	w.Write(context.Background(), Event{Action: "auth.login"}) // a failure is logged, never returned or panicking
	if len(f.events) != 1 || f.events[0].Outcome != Success {
		t.Fatalf("events = %+v", f.events)
	}
	var nilWriter *Writer
	nilWriter.Write(context.Background(), Event{Action: "x"})
}
