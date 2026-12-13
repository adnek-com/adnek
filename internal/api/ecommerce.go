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

// OrdersInput is the request of listOrders.
type OrdersInput struct {
	ID uint32 `path:"id" doc:"The website, app or group (site id)"`
	semantic.OrdersQuery
}

// OrdersOutput is the response of listOrders.
type OrdersOutput struct {
	Body struct {
		Orders []semantic.Order `json:"orders" nullable:"false"`
	}
}

// registerEcommerce adds the orders log. Products and categories are semantic queries (POST /api/v1/query with
// product_sku, product_name or product_category).
func registerEcommerce(api huma.API, h *handlers) {
	registerSubscriptions(api, h) // subscriptions.go
	huma.Register(api, op(huma.Operation{
		OperationID: "listOrders", Method: http.MethodGet, Path: "/api/v1/sites/{id}/orders",
		Summary: "List ecommerce orders",
		Description: "The newest orders of a site in a day range: order id, time, revenue, subtotal, tax, shipping, discount " +
			"(site currency) and items. No visit or visitor data. Re-sent order ids are listed once.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *OrdersInput) (*OrdersOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Orders == nil {
			return nil, huma.Error503ServiceUnavailable("orders are not available")
		}
		q := in.OrdersQuery
		// Checked after the site (not as required parameters): an invisible site stays a 404 whatever the query.
		if q.From == "" || q.To == "" {
			return nil, huma.Error400BadRequest("from and to are required (YYYY-MM-DD)")
		}
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		orders, err := h.o.Orders(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range")
		case err != nil:
			slog.ErrorContext(ctx, "list orders", "err", err)
			return nil, huma.Error500InternalServerError("listing orders failed")
		}
		out := &OrdersOutput{}
		out.Body.Orders = orders
		return out, nil
	})
}
