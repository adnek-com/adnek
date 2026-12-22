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

func TestGetBots(t *testing.T) {
	var got semantic.BotsQuery
	var fail error
	fn := func(_ context.Context, orgID, siteID uint32, q semantic.BotsQuery) (*semantic.BotsReport, error) {
		got = q
		if fail != nil {
			return nil, fail
		}
		return &semantic.BotsReport{Hits: 3, TopBots: []semantic.BotFigures{{Bot: "GPTBot", Category: "ai", Hits: 3}}}, nil
	}
	ai := func(_ context.Context, orgID, siteID uint32, q semantic.AITrafficQuery) (*semantic.AITrafficReport, error) {
		if fail != nil {
			return nil, fail
		}
		return &semantic.AITrafficReport{Crawlers: semantic.AITrafficGroup{Total: 3}}, nil
	}
	o := Options{Bots: fn, AITraffic: ai}
	const path = "/api/v1/sites/%d/bots?from=2026-03-01&to=2026-03-31&category=ai"
	resp := newTestAPIWith(t, o).Get(fmt.Sprintf(path, 3), bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"bot":"GPTBot"`) {
		t.Fatalf("status = %d: %s", resp.Code, resp.Body)
	}
	if got.Category != "ai" || got.Timezone != "Europe/Berlin" {
		t.Errorf("engine got %+v", got)
	}
	resp = newTestAPIWith(t, o).Get("/api/v1/sites/3/ai-traffic?from=2026-03-01&to=2026-03-31", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"crawlers":{"total":3`) {
		t.Fatalf("ai traffic status = %d: %s", resp.Code, resp.Body)
	}

	for name, tc := range map[string]struct {
		o    Options
		url  string
		tok  string
		err  error
		want int
	}{
		"foreign site":  {o, fmt.Sprintf(path, 2), "org1", nil, http.StatusNotFound},
		"missing scope": {o, fmt.Sprintf(path, 1), "ingest", nil, http.StatusForbidden},
		"no token":      {o, fmt.Sprintf(path, 1), "", nil, http.StatusUnauthorized},
		"no range":      {o, "/api/v1/sites/1/bots", "org1", nil, http.StatusBadRequest},
		"bad category":  {o, "/api/v1/sites/1/bots?from=2026-03-01&to=2026-03-31&category=x", "org1", nil, http.StatusUnprocessableEntity},
		"invalid":       {o, fmt.Sprintf(path, 1), "org1", fmt.Errorf("%w: bad range", semantic.ErrInvalidQuery), http.StatusUnprocessableEntity},
		"busy":          {o, "/api/v1/sites/1/ai-traffic?from=2026-03-01&to=2026-03-31", "org1", querylimit.ErrBusy, http.StatusTooManyRequests},
		"failure":       {o, fmt.Sprintf(path, 1), "org1", fmt.Errorf("clickhouse down"), http.StatusInternalServerError},
		"unavailable":   {Options{}, fmt.Sprintf(path, 1), "org1", nil, http.StatusServiceUnavailable},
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
