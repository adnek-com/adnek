package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Bots wraps the Bots report (Engine.Bots) so it counts against the limit.
func (l *Limiter) Bots(fetch semantic.BotsFunc) semantic.BotsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.BotsQuery) (*semantic.BotsReport, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}

// AITraffic wraps the AI traffic report (Engine.AITraffic) so it counts against the limit.
func (l *Limiter) AITraffic(fetch semantic.AITrafficFunc) semantic.AITrafficFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.AITrafficQuery) (*semantic.AITrafficReport, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
