package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// VisitLog is the visits log behind the limit (semantic.VisitLog); every call counts as one query of the org.
type VisitLog struct {
	l   *Limiter
	log *semantic.VisitLog
}

// Visits wraps v so its queries count against the limit.
func (l *Limiter) Visits(v *semantic.VisitLog) VisitLog { return VisitLog{l: l, log: v} }

// Visits is semantic.VisitLog.Visits behind the limit.
func (v VisitLog) Visits(ctx context.Context, orgID, siteID uint32, q semantic.VisitsQuery) (*semantic.VisitList, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer release()
	return v.log.Visits(ctx, orgID, siteID, q)
}

// Visit is semantic.VisitLog.Visit behind the limit.
func (v VisitLog) Visit(ctx context.Context, orgID, siteID uint32, key string) (*semantic.VisitDetail, uint64, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	return v.log.Visit(ctx, orgID, siteID, key)
}

// Visitor is semantic.VisitLog.Visitor behind the limit.
func (v VisitLog) Visitor(ctx context.Context, orgID, siteID uint32, key string) (*semantic.VisitorProfile, uint64, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	return v.log.Visitor(ctx, orgID, siteID, key)
}

// User is semantic.VisitLog.User behind the limit.
func (v VisitLog) User(ctx context.Context, orgID, siteID uint32, userID string) (*semantic.UserProfile, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer release()
	return v.log.User(ctx, orgID, siteID, userID)
}

// Recordings is semantic.VisitLog.Recordings behind the limit.
func (v VisitLog) Recordings(ctx context.Context, orgID, siteID uint32, q semantic.RecordingsQuery) (*semantic.RecordingList, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, err
	}
	defer release()
	return v.log.Recordings(ctx, orgID, siteID, q)
}

// Recording is semantic.VisitLog.Recording behind the limit.
func (v VisitLog) Recording(ctx context.Context, orgID, siteID uint32, id string) (*semantic.Recording, uint64, error) {
	release, err := v.l.Acquire(ctx, orgID)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	return v.log.Recording(ctx, orgID, siteID, id)
}
