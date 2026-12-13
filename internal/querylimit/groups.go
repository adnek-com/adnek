package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// GroupJourneys wraps a site group's journeys (Engine.GroupJourneys) so they count against the limit.
func (l *Limiter) GroupJourneys(fetch semantic.GroupJourneysFunc) semantic.GroupJourneysFunc {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, q semantic.JourneysQuery) (*semantic.GroupJourneys, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteIDs, q)
	}
}

// GroupFunnel wraps a cross-site funnel (Engine.GroupFunnel) so it counts against the limit.
func (l *Limiter) GroupFunnel(fetch semantic.GroupFunnelFunc) semantic.GroupFunnelFunc {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, q semantic.GroupFunnelQuery) (*semantic.GroupFunnelResult, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteIDs, q)
	}
}

// GroupFunnelBatch wraps the headlines of a group's saved funnels (Engine.GroupFunnelBatch): one slot for the whole
// batch, which runs the funnels one after the other.
func (l *Limiter) GroupFunnelBatch(fetch semantic.GroupFunnelBatchFunc) semantic.GroupFunnelBatchFunc {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, qs []semantic.GroupFunnelQuery) ([]semantic.GroupFunnelHeadline, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteIDs, qs)
	}
}
