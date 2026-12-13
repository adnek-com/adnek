package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Exception wraps the exception group detail (Engine.Exception) so it counts against the limit.
func (l *Limiter) Exception(fetch semantic.ExceptionFunc) semantic.ExceptionFunc {
	return func(ctx context.Context, orgID, siteID uint32, fingerprint string) (*semantic.ExceptionGroup, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, fingerprint)
	}
}

// ErrorGroups wraps the error group list (Engine.ErrorGroups) so it counts against the limit.
func (l *Limiter) ErrorGroups(list semantic.ErrorGroupsFunc) semantic.ErrorGroupsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return list(ctx, orgID, siteID, q)
	}
}
