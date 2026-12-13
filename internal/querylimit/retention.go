package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Retention wraps a cohort table (Engine.Retention) so it counts against the limit; the follow-up count of an empty
// table runs in the same slot.
func (l *Limiter) Retention(fetch semantic.RetentionFunc) semantic.RetentionFunc {
	return func(ctx context.Context, s semantic.Scope, q semantic.RetentionQuery) (*semantic.RetentionResult, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, q)
	}
}
