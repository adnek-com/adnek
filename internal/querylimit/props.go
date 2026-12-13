package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// PropKeys wraps a prop key listing so it counts against the org's concurrent-query cap.
func (l *Limiter) PropKeys(fetch semantic.PropKeysFunc) semantic.PropKeysFunc {
	return func(ctx context.Context, s semantic.Scope, siteID uint32, eventName string) ([]semantic.PropKey, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, s, siteID, eventName)
	}
}
