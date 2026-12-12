package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Orders wraps the orders log (Engine.Orders) so it counts against the limit.
func (l *Limiter) Orders(fetch semantic.OrdersFunc) semantic.OrdersFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.OrdersQuery) ([]semantic.Order, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
