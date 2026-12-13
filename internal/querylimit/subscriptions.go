package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Subscriptions wraps the Subscriptions report (Engine.Subscriptions) so it counts against the limit.
func (l *Limiter) Subscriptions(fetch semantic.SubscriptionsFunc) semantic.SubscriptionsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.SubscriptionsQuery) (*semantic.SubscriptionsReport, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
