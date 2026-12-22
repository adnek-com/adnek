package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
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
			"custom events are skipped. A group reports the aggregate of its members (stats:read on each). Filters on visitor-level " +
			"dimensions (such as user_id) need visits:read on the site and are refused with 403 otherwise, and always for a group; " +
			"an invalid query is 422.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *TransitionsInput) (*TransitionsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Transitions == nil {
			return nil, huma.Error503ServiceUnavailable("transitions are not available")
		}
		scope, err := h.querySites(ctx, []uint32{s.ID}) // a group: its members, aggregates only
		if err != nil {
			return nil, err
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := h.o.Transitions(ctx, scope, q)
		if err != nil {
			return nil, queryError(ctx, err, "transitions failed")
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "transitions",
				Details: map[string]any{"site_ids": scope.SiteIDs}})
		}
		return &TransitionsOutput{Body: res}, nil
	})
}
