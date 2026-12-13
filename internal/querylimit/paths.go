package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Paths wraps the Paths report (Engine.Paths) so it counts against the limit.
func (l *Limiter) Paths(fetch semantic.PathsFunc) semantic.PathsFunc {
	return func(ctx context.Context, s semantic.Scope, q semantic.PathsQuery) (*semantic.Paths, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, q)
	}
}
