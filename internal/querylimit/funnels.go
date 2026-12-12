package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Funnel wraps fetch with the per-org limit (a comparison's second query runs in the same slot).
func (l *Limiter) Funnel(fetch semantic.FunnelFunc) semantic.FunnelFunc {
	return func(ctx context.Context, s semantic.Scope, siteID uint32, def sites.FunnelDefinition, q semantic.FunnelRun) (*semantic.FunnelResult, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, siteID, def, q)
	}
}

// FunnelBatch wraps fetch with the per-org limit: one slot for the whole batch (one query).
func (l *Limiter) FunnelBatch(fetch semantic.FunnelBatchFunc) semantic.FunnelBatchFunc {
	return func(ctx context.Context, s semantic.Scope, siteID uint32, defs []sites.FunnelDefinition, q semantic.FunnelBatchRun) ([]semantic.FunnelHeadline, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, siteID, defs, q)
	}
}
