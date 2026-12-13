package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// RawEvents wraps the raw events reader (Engine.RawEvents) so every page counts against the limit.
func (l *Limiter) RawEvents(fetch semantic.RawEventsFunc) semantic.RawEventsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.RawEventsQuery) (*semantic.RawEventPage, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
