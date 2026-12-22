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

func TestGetTransitions(t *testing.T) {
	var got struct {
		org, site uint32
		q         semantic.TransitionsQuery
	}
	var fail error
	fn := func(_ context.Context, s semantic.Scope, q semantic.TransitionsQuery) (*semantic.Transitions, error) {
		got.org, got.site, got.q = s.OrgID, s.SiteIDs[0], q
		if fail != nil {
			return nil, fail
		}
		return &semantic.Transitions{Page: q.Page, Pageviews: 3, Previous: []semantic.TransitionGroup{},
			Next: []semantic.TransitionGroup{{Kind: "exit", Count: 3, Share: 1, Items: []semantic.TransitionItem{}, Others: 3, OthersCount: 1}}}, nil
	}
	api := newTestAPIWith(t, Options{Transitions: fn})
	body := map[string]any{"page": "/pricing", "from": "2026-03-01", "to": "2026-03-31"}

	resp := api.Post("/api/v1/sites/3/transitions", bearer("org1"), body)
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"next":[{"kind":"exit","count":3,"share":1,"items":[],"others":3,"others_count":1}]`) {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	if got.org != 1 || got.site != 3 || got.q.Page != "/pricing" || got.q.Timezone != "Europe/Berlin" {
		t.Errorf("engine got %+v, want org 1, site 3, the site's timezone", got)
	}

	for name, tc := range map[string]struct {
		o    Options
		site int
		tok  string
		err  error
		body map[string]any
		want int
	}{
		"foreign site":  {Options{Transitions: fn}, 2, "org1", nil, body, http.StatusNotFound},
		"unknown site":  {Options{Transitions: fn}, 99, "org1", nil, body, http.StatusNotFound},
		"missing scope": {Options{Transitions: fn}, 1, "ingest", nil, body, http.StatusForbidden},
		"no token":      {Options{Transitions: fn}, 1, "", nil, body, http.StatusUnauthorized},
		"invalid":       {Options{Transitions: fn}, 1, "org1", fmt.Errorf("%w: bad range", semantic.ErrInvalidQuery), body, http.StatusUnprocessableEntity},
		"busy":          {Options{Transitions: fn}, 1, "org1", querylimit.ErrBusy, body, http.StatusTooManyRequests},
		"timeout":       {Options{Transitions: fn}, 1, "org1", context.DeadlineExceeded, body, http.StatusGatewayTimeout},
		"failure":       {Options{Transitions: fn}, 1, "org1", fmt.Errorf("clickhouse down"), body, http.StatusInternalServerError},
		"no page":       {Options{Transitions: fn}, 1, "org1", nil, map[string]any{"from": "2026-03-01", "to": "2026-03-31"}, http.StatusUnprocessableEntity},
		"unavailable":   {Options{}, 1, "org1", nil, body, http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			fail = tc.err
			args := []any{tc.body}
			if tc.tok != "" {
				args = append([]any{bearer(tc.tok)}, args...)
			}
			resp := newTestAPIWith(t, tc.o).Post(fmt.Sprintf("/api/v1/sites/%d/transitions", tc.site), args...)
			if resp.Code != tc.want {
				t.Errorf("status = %d, want %d: %s", resp.Code, tc.want, resp.Body)
			}
			if strings.Contains(resp.Body.String(), "clickhouse down") {
				t.Error("internal error leaked")
			}
		})
	}
}
