package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

func TestGetSubscriptions(t *testing.T) {
	var got struct {
		org, site uint32
		q         semantic.SubscriptionsQuery
	}
	var fail error
	fn := func(_ context.Context, orgID, siteID uint32, q semantic.SubscriptionsQuery) (*semantic.SubscriptionsReport, error) {
		got.org, got.site, got.q = orgID, siteID, q
		if fail != nil {
			return nil, fail
		}
		pro := semantic.SubscriptionFigures{Plan: "pro", NewSubscriptions: 2, Active: 3, MRR: 29.97}
		return &semantic.SubscriptionsReport{Totals: semantic.SubscriptionFigures{NewSubscriptions: 2, Active: 3, MRR: 29.97},
			Plans: []semantic.SubscriptionFigures{pro}}, nil
	}
	const path = "/api/v1/sites/%d/subscriptions?from=2026-03-01&to=2026-03-31"
	resp := newTestAPIWith(t, Options{Subscriptions: fn}).Get(fmt.Sprintf(path, 3), bearer("org1"))
	body := resp.Body.String()
	if resp.Code != http.StatusOK || !strings.Contains(body, `"currency":"USD"`) || !strings.Contains(body, `"plan":"pro"`) ||
		!strings.Contains(body, `"mrr":29.97`) || !strings.Contains(body, `"trial_to_paid_rate":null`) {
		t.Fatalf("status = %d: %s", resp.Code, body)
	}
	if got.org != 1 || got.site != 3 || got.q.From != "2026-03-01" || got.q.Timezone != "Europe/Berlin" {
		t.Errorf("engine got %+v, want org 1, site 3 and the site's timezone", got)
	}

	for name, tc := range map[string]struct {
		o    Options
		url  string
		tok  string
		err  error
		want int
	}{
		"foreign site":      {Options{Subscriptions: fn}, fmt.Sprintf(path, 2), "org1", nil, http.StatusNotFound},
		"missing scope":     {Options{Subscriptions: fn}, fmt.Sprintf(path, 1), "ingest", nil, http.StatusForbidden},
		"no token":          {Options{Subscriptions: fn}, fmt.Sprintf(path, 1), "", nil, http.StatusUnauthorized},
		"no range":          {Options{Subscriptions: fn}, "/api/v1/sites/1/subscriptions", "org1", nil, http.StatusBadRequest},
		"foreign, no range": {Options{Subscriptions: fn}, "/api/v1/sites/2/subscriptions", "org1", nil, http.StatusNotFound},
		"invalid":           {Options{Subscriptions: fn}, fmt.Sprintf(path, 1), "org1", fmt.Errorf("%w: bad range", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		"busy":              {Options{Subscriptions: fn}, fmt.Sprintf(path, 1), "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":           {Options{Subscriptions: fn}, fmt.Sprintf(path, 1), "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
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
