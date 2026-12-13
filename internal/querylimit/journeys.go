package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Journeys wraps a group's journeys (Engine.Journeys) so they count against the limit.
func (l *Limiter) Journeys(fetch semantic.JourneysFunc) semantic.JourneysFunc {
	return func(ctx context.Context, orgID uint32, siteIDs []uint32, q semantic.JourneysQuery) (*semantic.Journeys, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteIDs, q)
	}
}
