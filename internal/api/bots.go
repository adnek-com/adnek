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
	"github.com/adnek-com/adnek/internal/sites"
)

// BotsInput is the request of getBots.
type BotsInput struct {
	ID uint32 `path:"id" doc:"The website (site id)"`
	semantic.BotsQuery
}

// BotsOutput is the response of getBots.
type BotsOutput struct {
	Body *semantic.BotsReport
}

// AITrafficInput is the request of getAITraffic.
type AITrafficInput struct {
	ID uint32 `path:"id" doc:"The website (site id)"`
	semantic.AITrafficQuery
}

// AITrafficOutput is the response of getAITraffic.
type AITrafficOutput struct {
	Body *semantic.AITrafficReport
}

// registerBots adds the Bots and AI traffic reports (docs/tracking/bots-and-ai.md).
func registerBots(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getBots", Method: http.MethodGet, Path: "/api/v1/sites/{id}/bots",
		Summary: "Get the Bots report",
		Description: "Crawlers, AI bots, link previews, monitors and scripts that requested the website in a day range: hits per " +
			"category and source, the top bots and pages, and hits per day and category. Bots are seen by the tracker only " +
			"when they run JavaScript; server logs (log import, CloudFront, Cloudflare) show the others. No visit or visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *BotsInput) (*BotsOutput, error) {
		s, err := h.botSite(ctx, in.ID, in.From, in.To, h.o.Bots == nil)
		if err != nil {
			return nil, err
		}
		q := in.BotsQuery
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		rep, err := h.o.Bots(ctx, s.OrgID, s.ID, q)
		if err != nil {
			return nil, botQueryError(ctx, "bots report", err)
		}
		return &BotsOutput{Body: rep}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getAITraffic", Method: http.MethodGet, Path: "/api/v1/sites/{id}/ai-traffic",
		Summary: "Get the AI traffic report",
		Description: "AI traffic of a website in a day range, in four kinds: visits referred by AI assistants (channel ai_assistant), " +
			"visits of AI agents that sign their requests (Signature-Agent), pages AI assistants fetched because a person asked " +
			"(ChatGPT-User, …) and AI crawler requests (GPTBot, …); per kind the total, top sources and pages, and per day. " +
			"Fetches and crawlers mostly come from server logs. No visit or visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *AITrafficInput) (*AITrafficOutput, error) {
		s, err := h.botSite(ctx, in.ID, in.From, in.To, h.o.AITraffic == nil)
		if err != nil {
			return nil, err
		}
		q := in.AITrafficQuery
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		rep, err := h.o.AITraffic(ctx, s.OrgID, s.ID, q)
		if err != nil {
			return nil, botQueryError(ctx, "ai traffic report", err)
		}
		return &AITrafficOutput{Body: rep}, nil
	})
}

// botSite authorizes stats:read on a website for the bot reports and checks the range (after the site, so an
// invisible site stays a 404 whatever the query).
func (h *handlers) botSite(ctx context.Context, id uint32, from, to string, off bool) (sites.Site, error) {
	_, s, err := h.site(ctx, authz.StatsRead, id)
	switch {
	case err != nil:
		return s, err
	case off:
		return s, huma.Error503ServiceUnavailable("the report is not available")
	case s.Kind == sites.KindGroup:
		return s, huma.Error400BadRequest("bot and AI traffic reports are per website, not per group")
	case from == "" || to == "":
		return s, huma.Error400BadRequest("from and to are required (YYYY-MM-DD)")
	}
	return s, nil
}

func botQueryError(ctx context.Context, what string, err error) error {
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, querylimit.ErrBusy):
		return busy(err)
	case errors.Is(err, context.DeadlineExceeded):
		return huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range")
	}
	slog.ErrorContext(ctx, what, "err", err)
	return huma.Error500InternalServerError("the " + what + " failed")
}
