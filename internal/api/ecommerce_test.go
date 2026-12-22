package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

func TestListOrders(t *testing.T) {
	var got struct {
		org, site uint32
		q         semantic.OrdersQuery
	}
	var fail error
	fn := func(_ context.Context, orgID, siteID uint32, q semantic.OrdersQuery) ([]semantic.Order, error) {
		got.org, got.site, got.q = orgID, siteID, q
		if fail != nil {
			return nil, fail
		}
		return []semantic.Order{{OrderID: "A-1", Time: time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC), Revenue: 33.9, Currency: "EUR",
			Items: []semantic.OrderItem{{SKU: "MUG", Name: "Mug", Price: 12.5, Quantity: 2}}}}, nil
	}
	const path = "/api/v1/sites/%d/orders?from=2026-03-01&to=2026-03-31"
	resp := newTestAPIWith(t, Options{Orders: fn}).Get(fmt.Sprintf(path, 3), bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"order_id":"A-1"`) ||
		!strings.Contains(resp.Body.String(), `"items":[{"sku":"MUG","name":"Mug","category":"","price":12.5,"quantity":2}]`) {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	if got.org != 1 || got.site != 3 || got.q.From != "2026-03-01" || got.q.Timezone != "Europe/Berlin" || got.q.Limit != 50 {
		t.Errorf("engine got %+v, want org 1, site 3, the site's timezone, default limit 50", got)
	}

	for name, tc := range map[string]struct {
		o    Options
		url  string
		tok  string
		err  error
		want int
	}{
		"foreign site":      {Options{Orders: fn}, fmt.Sprintf(path, 2), "org1", nil, http.StatusNotFound},
		"missing scope":     {Options{Orders: fn}, fmt.Sprintf(path, 1), "ingest", nil, http.StatusForbidden},
		"no token":          {Options{Orders: fn}, fmt.Sprintf(path, 1), "", nil, http.StatusUnauthorized},
		"no range":          {Options{Orders: fn}, "/api/v1/sites/1/orders", "org1", nil, http.StatusBadRequest},
		"foreign, no range": {Options{Orders: fn}, "/api/v1/sites/2/orders", "org1", nil, http.StatusNotFound},
		"limit too big":     {Options{Orders: fn}, fmt.Sprintf(path, 1) + "&limit=501", "org1", nil, http.StatusUnprocessableEntity},
		"invalid":           {Options{Orders: fn}, fmt.Sprintf(path, 1), "org1", fmt.Errorf("%w: bad range", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		"busy":              {Options{Orders: fn}, fmt.Sprintf(path, 1), "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":           {Options{Orders: fn}, fmt.Sprintf(path, 1), "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
		"unavailable":       {Options{}, fmt.Sprintf(path, 1), "org1", nil, http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			fail = tc.err
			var args []any
			if tc.tok != "" {
				args = append(args, bearer(tc.tok))
			}
			resp := newTestAPIWith(t, tc.o).Get(tc.url, args...)
			if resp.Code != tc.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
			if strings.Contains(resp.Body.String(), "clickhouse down") {
				t.Error("internal error leaked")
			}
		})
	}
}
