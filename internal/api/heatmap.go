package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// HeatmapInput is the request of getHeatmap.
type HeatmapInput struct {
	ID   uint32 `path:"id" doc:"The website (site id)"`
	Body semantic.HeatmapQuery
}

// HeatmapOutput is the response of getHeatmap.
type HeatmapOutput struct {
	Body *semantic.Heatmap
}

func registerHeatmap(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getHeatmap", Method: http.MethodPost, Path: "/api/v1/sites/{id}/heatmap",
		Summary: "Heatmap of a page",
		Description: "Clicks, mouse moves and scroll reach of one page of a website on one device class (viewport width), from the " +
			"sampled page loads of the heatmaps feature: the pages with heatmap data, the most-clicked elements, the scroll reach per " +
			"10 % of the page height and the click or move points for the overlay. frame_origin is the page's origin when its host is " +
			"the website's domain or an allowed host. Aggregates only; heatmaps hold no visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *HeatmapInput) (*HeatmapOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Heatmap == nil {
			return nil, huma.Error503ServiceUnavailable("heatmaps are not available")
		}
		if s.Kind != sites.KindWebsite && s.Kind != "" {
			return nil, huma.Error422UnprocessableEntity("heatmaps are recorded per website")
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := h.o.Heatmap(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range")
		case err != nil:
			slog.ErrorContext(ctx, "heatmap", "err", err)
			return nil, huma.Error500InternalServerError("heatmap failed")
		}
		res.FrameOrigin = h.frameOrigin(ctx, s, res.URL)
		return &HeatmapOutput{Body: res}, nil
	})
}

// frameOrigin returns the origin of page when its host is s's domain (or a subdomain) or one of its allowed hosts
// now, else "": the only origin the UI may frame and send the heatmap to (docs/tracking/heatmaps.md#security).
func (h *handlers) frameOrigin(ctx context.Context, s sites.Site, page string) string {
	u, err := url.Parse(page)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	p := sites.DefaultPrivacy()
	if h.o.Privacy != nil {
		if p, err = h.o.Privacy.GetPrivacy(ctx, s.OrgID, s.ID); err != nil {
			slog.WarnContext(ctx, "heatmap: privacy settings", "err", err)
			return ""
		}
	}
	if !p.AllowsHost(s.Domain, u.Hostname()) {
		return ""
	}
	return u.Scheme + "://" + u.Host
}
