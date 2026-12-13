package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Attribution wraps conversion attribution (Engine.Attribution) so it counts against the limit.
func (l *Limiter) Attribution(fetch semantic.AttributionFunc) semantic.AttributionFunc {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, q semantic.AttributionQuery) (*semantic.Attribution, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteIDs, q)
	}
}
