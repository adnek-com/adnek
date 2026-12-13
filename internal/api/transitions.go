package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// TransitionsInput is the request of getTransitions.
type TransitionsInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body semantic.TransitionsQuery
}

// TransitionsOutput is the response of getTransitions.
type TransitionsOutput struct {
	Body *semantic.Transitions
}

func registerTransitions(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getTransitions", Method: http.MethodPost, Path: "/api/v1/sites/{id}/transitions",
		Summary: "Transitions of a page",
		Description: "Where the pageviews of one page came from (previous page, site search, or the visit's entrance by channel) " +
			"and where they went next (page, site search, outlink, download or exit). Each side adds up to the page's pageviews; " +
			"custom events are skipped.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *TransitionsInput) (*TransitionsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Transitions == nil {
			return nil, huma.Error503ServiceUnavailable("transitions are not available")
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := h.o.Transitions(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range or add filters")
		case err != nil:
			slog.ErrorContext(ctx, "transitions", "err", err)
			return nil, huma.Error500InternalServerError("transitions failed")
		}
		return &TransitionsOutput{Body: res}, nil
	})
}
