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

// SubscriptionsInput is the request of getSubscriptions.
type SubscriptionsInput struct {
	ID uint32 `path:"id" doc:"The website or app (site id)"`
	semantic.SubscriptionsQuery
}

// SubscriptionsOutput is the response of getSubscriptions.
type SubscriptionsOutput struct {
	Body struct {
		Currency string `json:"currency" doc:"The site currency of every amount."`
		semantic.SubscriptionsReport
	}
}

// registerSubscriptions adds the Subscriptions report (docs/tracking/subscriptions.md).
func registerSubscriptions(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getSubscriptions", Method: http.MethodGet, Path: "/api/v1/sites/{id}/subscriptions",
		Summary: "Get the Subscriptions report",
		Description: "Subscription figures of a website or app in a day range, from the subscription events " +
			"(subscription_started, trial_started, trial_converted, subscription_renewed, subscription_cancelled, " +
			"subscription_refunded): new subscriptions, trials and trial-to-paid rate, renewals, cancellations and churn " +
			"rate, revenue, and at the end of the range the active subscriptions and an MRR proxy; in total and per plan " +
			"(site currency). No visit or visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SubscriptionsInput) (*SubscriptionsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Subscriptions == nil {
			return nil, huma.Error503ServiceUnavailable("the subscriptions report is not available")
		}
		q := in.SubscriptionsQuery
		// Checked after the site (not as required parameters): an invisible site stays a 404 whatever the query.
		if q.From == "" || q.To == "" {
			return nil, huma.Error400BadRequest("from and to are required (YYYY-MM-DD)")
		}
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		rep, err := h.o.Subscriptions(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range")
		case err != nil:
			slog.ErrorContext(ctx, "subscriptions report", "err", err)
			return nil, huma.Error500InternalServerError("the subscriptions report failed")
		}
		out := &SubscriptionsOutput{}
		out.Body.Currency, out.Body.SubscriptionsReport = s.Currency, *rep
		return out, nil
	})
}
