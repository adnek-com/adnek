package querylimit

import (
	"context"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Forms wraps the forms report (Engine.Forms) so it counts against the limit.
func (l *Limiter) Forms(fetch semantic.FormsFunc) semantic.FormsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.FormsQuery) (*semantic.FormsReport, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}

// Media wraps the media report (Engine.Media) so it counts against the limit.
func (l *Limiter) Media(fetch semantic.MediaFunc) semantic.MediaFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.MediaQuery) (*semantic.MediaReport, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
