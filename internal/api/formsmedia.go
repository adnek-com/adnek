package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

// FormsInput is the request of getForms.
type FormsInput struct {
	ID uint32 `path:"id" doc:"The website (site id)"`
	semantic.FormsQuery
}

// FormsOutput is the response of getForms.
type FormsOutput struct {
	Body semantic.FormsReport
}

// MediaInput is the request of getMedia.
type MediaInput struct {
	ID uint32 `path:"id" doc:"The website (site id)"`
	semantic.MediaQuery
}

// MediaOutput is the response of getMedia.
type MediaOutput struct {
	Body semantic.MediaReport
}

// registerFormsMedia adds the forms and media reports (docs/tracking/forms-and-media.md).
func registerFormsMedia(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getForms", Method: http.MethodGet, Path: "/api/v1/sites/{id}/forms",
		Summary: "Get the forms report",
		Description: "Form analytics of a website in a day range (the forms feature): per form views, starters, start rate, " +
			"submissions, abandons, conversion rate and average time to submit. With form, only that form and its fields in " +
			"form order: how many started forms reached each field, drop-offs (abandoned forms whose last field it was), " +
			"time focused, hesitation before typing, refocuses, corrections and invalid reports. No field values are ever " +
			"collected; no visit or visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *FormsInput) (*FormsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Forms == nil {
			return nil, huma.Error503ServiceUnavailable("the forms report is not available")
		}
		q := in.FormsQuery
		if q.From == "" || q.To == "" { // after the site: an invisible site stays a 404 whatever the query
			return nil, huma.Error400BadRequest("from and to are required (YYYY-MM-DD)")
		}
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		rep, err := h.o.Forms(ctx, s.OrgID, s.ID, q)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		return &FormsOutput{Body: *rep}, nil
	})
	huma.Register(api, op(huma.Operation{
		OperationID: "getMedia", Method: http.MethodGet, Path: "/api/v1/sites/{id}/media",
		Summary: "Get the media report",
		Description: "Media analytics of a website in a day range (the media feature: HTML5 video and audio, YouTube and " +
			"Vimeo embeds): per media impressions, plays, play rate, plays reaching 25, 50 and 75 %, completions, " +
			"completion rate, total and average time watched, pauses and seeks. With media, only that one. No visit or " +
			"visitor data.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *MediaInput) (*MediaOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Media == nil {
			return nil, huma.Error503ServiceUnavailable("the media report is not available")
		}
		q := in.MediaQuery
		if q.From == "" || q.To == "" {
			return nil, huma.Error400BadRequest("from and to are required (YYYY-MM-DD)")
		}
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		rep, err := h.o.Media(ctx, s.OrgID, s.ID, q)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		return &MediaOutput{Body: *rep}, nil
	})
}
