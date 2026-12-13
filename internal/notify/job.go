package notify

import (
	"context"
	"time"
)

// LockKey is the Postgres advisory lock key of the notifications job ("adnekntf").
const LockKey int64 = 0x61646e656b6e7466

// keepLog is how long delivery log rows are kept.
const keepLog = 90 * 24 * time.Hour

// Job runs alerts, scheduled reports and the delivery outbox on one pod at a time.
type Job struct {
	Svc      *Service
	Interval time.Duration // default 1 minute
}

// Run checks 30 s after start (lets a rollout settle), then every Interval, until ctx is done. Errors are logged;
// the next check retries.
func (j *Job) Run(ctx context.Context) error {
	every := j.Interval
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if _, err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
				j.Svc.log().Warn("notifications run failed", "err", err)
			}
			t.Reset(every)
		}
	}
}

// RunOnce evaluates due alerts, sends due reports, delivers pending messages and prunes the log. ran is false
// when another pod holds the lock. A failing alert or report is logged and retried on the next run.
// ponytail: one pod evaluates every org sequentially; shard by org (lock per org) if a run outgrows the interval.
func (j *Job) RunOnce(ctx context.Context) (ran bool, err error) {
	s := j.Svc
	unlock, ok, err := s.Store.TryAdvisoryLock(ctx, LockKey)
	if err != nil || !ok {
		return false, err
	}
	defer unlock()
	now := s.now()

	alerts, err := s.Store.EnabledAlerts(ctx)
	if err != nil {
		return true, err
	}
	siteCache := map[uint32]bool{}
	for _, a := range alerts {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		list, err := s.Sites.SitesByIDs(ctx, []uint32{a.SiteID})
		if err != nil || len(list) == 0 || list[0].OrgID != a.OrgID {
			if !siteCache[a.SiteID] {
				s.log().Warn("alert site not found", "alert", a.ID, "site", a.SiteID, "err", err)
				siteCache[a.SiteID] = true
			}
			continue
		}
		if _, err := s.evaluateAlert(ctx, a, list[0], now); err != nil {
			s.log().Error("alert evaluation failed", "org", a.OrgID, "alert", a.ID, "err", err)
		}
	}

	if err := s.errorGroupEvents(ctx, now); err != nil { // errors.go: error_group webhooks
		s.log().Error("error group webhooks failed", "err", err)
	}

	reports, err := s.Store.EnabledReports(ctx)
	if err != nil {
		return true, err
	}
	for _, r := range reports {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if sent, err := s.sendReport(ctx, r, now); err != nil {
			s.log().Error("scheduled report failed", "org", r.OrgID, "report", r.ID, "err", err)
		} else if sent {
			s.log().Info("scheduled report queued", "org", r.OrgID, "report", r.ID)
		}
	}

	sent, failed, err := s.deliverPending(ctx, now)
	if sent+failed > 0 {
		s.log().Info("notifications delivered", "sent", sent, "failed", failed)
	}
	if err != nil {
		return true, err
	}
	if _, err := s.Store.PruneDeliveries(ctx, now.Add(-keepLog)); err != nil {
		return true, err
	}
	return true, nil
}
