package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Experiments wraps the Experiments report (Engine.Experiments) so it counts against the limit: the discovery and
// the per-experiment queries run in one slot, one after the other.
func (l *Limiter) Experiments(fetch semantic.ExperimentsFunc) semantic.ExperimentsFunc {
	return func(ctx context.Context, s semantic.Scope, q semantic.ExperimentsQuery) (*semantic.ExperimentsResult, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, q)
	}
}
