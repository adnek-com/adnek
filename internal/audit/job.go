package audit

import (
	"context"
	"log/slog"
	"time"
)

// LockKey is the Postgres advisory lock key of the audit maintenance job ("adnekaud").
const LockKey int64 = 0x61646e656b617564

// IPTruncateAfter is how long full client IPs are kept in the audit log (§4.8).
const IPTruncateAfter = 30 * 24 * time.Hour

// Retention defaults (§4.8, docs/configuration.md). Events whose action starts with one of LongKept stay at least
// LongRetentionMonths: gdpr.* prove that data subject requests were handled (GDPR Art. 5(2) accountability), and
// instance.* are the operator's own actions (setup, instance-admin grants, instance-wide log access).
const (
	DefaultRetentionMonths = 13
	LongRetentionMonths    = 36
)

// LongKept are the action prefixes kept LongRetentionMonths (or the default retention when that is longer).
var LongKept = []string{"gdpr.", "instance."}

// MaintenanceStore is the Postgres side of the daily job.
type MaintenanceStore interface {
	TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)
	// EnsureAuditPartitions creates the partitions of the current and the next two months (idempotent).
	EnsureAuditPartitions(ctx context.Context) error
	// TruncateAuditIPs reduces IPs recorded before cutoff to /24 or /48 and returns how many rows changed.
	TruncateAuditIPs(ctx context.Context, cutoff time.Time) (int64, error)
	// PurgeAuditEvents deletes rows before cutoff whose action has none of the keep prefixes, and every row before
	// longCutoff (<= cutoff), dropping whole monthly partitions where it can.
	PurgeAuditEvents(ctx context.Context, cutoff, longCutoff time.Time, keep []string) (dropped int, deleted int64, err error)
}

// Job keeps audit_events writable and minimal: partitions ahead, IPs truncated after 30 days, rows past retention
// deleted. It runs on start and then daily, on one pod at a time (advisory lock, like internal/retention). Now
// defaults to time.Now.
type Job struct {
	Store MaintenanceStore
	Log   *slog.Logger
	Now   func() time.Time
	// RetentionMonths is how long events are kept (ADNEK_AUDIT_RETENTION_MONTHS); LongKept actions stay at least
	// LongRetentionMonths. 0 keeps everything.
	RetentionMonths int
}

// Run runs once right away (inserts fail once no partition matches), then every 24 h, until ctx is done.
func (j *Job) Run(ctx context.Context) error {
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
				j.log().Warn("audit maintenance failed", "err", err)
			}
			t.Reset(24 * time.Hour)
		}
	}
}

// RunOnce ensures partitions, truncates old IPs and purges rows past retention. ran is false when another pod
// holds the lock.
func (j *Job) RunOnce(ctx context.Context) (ran bool, err error) {
	unlock, ok, err := j.Store.TryAdvisoryLock(ctx, LockKey)
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	if err := j.Store.EnsureAuditPartitions(ctx); err != nil {
		return true, err
	}
	now := time.Now
	if j.Now != nil {
		now = j.Now
	}
	t := now().UTC()
	n, err := j.Store.TruncateAuditIPs(ctx, t.Add(-IPTruncateAfter))
	if err != nil {
		return true, err
	}
	if n > 0 {
		j.log().Info("audit ips truncated", "rows", n)
	}
	if j.RetentionMonths <= 0 {
		return true, nil
	}
	cutoff, longCutoff := Cutoffs(t, j.RetentionMonths)
	dropped, deleted, err := j.Store.PurgeAuditEvents(ctx, cutoff, longCutoff, LongKept)
	if dropped > 0 || deleted > 0 {
		j.log().Info("audit events purged", "partitions_dropped", dropped, "rows_deleted", deleted, "before", cutoff)
	}
	return true, err
}

// Cutoffs returns the retention cutoffs at now: events before cutoff go unless their action starts with a LongKept prefix, and every event before
// longCutoff goes.
func Cutoffs(now time.Time, months int) (cutoff, longCutoff time.Time) {
	cutoff = now.AddDate(0, -months, 0)
	longCutoff = now.AddDate(0, -max(months, LongRetentionMonths), 0)
	return cutoff, longCutoff
}

func (j *Job) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}
