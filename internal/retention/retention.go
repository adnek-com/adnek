// Package retention deletes events older than each site's retention period. It runs in the worker role:
// at most once per UTC day per site, and on one pod at a time (a Postgres advisory lock), so any number
// of workers is safe.
package retention

import (
	"context"
	"log/slog"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/sites"
)

// LockKey is the Postgres advisory lock key of the retention job ("adnekret").
const LockKey int64 = 0x61646e656b726574

// Store is the metadata side (Postgres).
type Store interface {
	TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)
	// RetentionDue returns sites with Privacy.RetentionMonths > 0 whose job has not finished since dayStart.
	RetentionDue(ctx context.Context, dayStart time.Time) ([]sites.Site, error)
	MarkRetentionRan(ctx context.Context, siteID uint32, at time.Time) error
}

// Deleter deletes a site's events before a time and returns how many rows matched (ClickHouse).
type Deleter interface {
	DeleteEventsBefore(ctx context.Context, orgID, siteID uint32, before time.Time) (uint64, error)
}

// Job is the retention scheduler. Now defaults to time.Now, Log to slog.Default.
type Job struct {
	Store  Store
	Events Deleter
	Log    *slog.Logger
	Now    func() time.Time

	// Deleted sites (SEC-06, sitedeletions.go): optional; both set = drain the queue on every run, sweep daily.
	Deletions DeletionQueue
	Purger    SitePurger
	lastSweep time.Time
	// Audit records the sites the trash purge deleted for good; nil discards.
	Audit *audit.Writer

	// Recordings expires session recordings past their retention on every run (recordings.Service); nil: none.
	Recordings interface {
		Expire(ctx context.Context) error
	}
}

// Run checks a minute after start (lets a rollout settle), then hourly, until ctx is done. A site still runs
// at most once per UTC day. Errors are logged; the next check retries.
func (j *Job) Run(ctx context.Context) error {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
				j.log().Warn("retention run failed", "err", err)
			}
			t.Reset(time.Hour)
		}
	}
}

// RunOnce deletes old events of every due site. ran is false when another pod holds the lock.
// A failing site is logged and retried on the next check; the others still run.
func (j *Job) RunOnce(ctx context.Context) (ran bool, err error) {
	unlock, ok, err := j.Store.TryAdvisoryLock(ctx, LockKey)
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	now := time.Now
	if j.Now != nil {
		now = j.Now
	}
	start := now().UTC()
	due, err := j.Store.RetentionDue(ctx, start.Truncate(24*time.Hour))
	if err != nil {
		return true, err
	}
	for _, s := range due {
		cutoff := s.PrivacySettings().RetentionCutoff(start, s.Location())
		n, err := j.Events.DeleteEventsBefore(ctx, s.OrgID, s.ID, cutoff)
		if err != nil {
			j.log().Error("retention delete failed", "org", s.OrgID, "site", s.ID, "err", err)
			continue
		}
		if err := j.Store.MarkRetentionRan(ctx, s.ID, now().UTC()); err != nil {
			j.log().Error("retention mark failed", "site", s.ID, "err", err)
			continue
		}
		j.log().Info("retention applied", "org", s.OrgID, "site", s.ID, "months", s.PrivacySettings().RetentionMonths,
			"before", cutoff.Format(time.DateOnly), "rows", n)
	}
	j.purgeDeleted(ctx, start)
	if j.Recordings != nil {
		if err := j.Recordings.Expire(ctx); err != nil {
			j.log().Error("recordings expiry failed", "err", err)
		}
	}
	return true, nil
}

func (j *Job) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}
