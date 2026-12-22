package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// PathsInput is the request of getPaths.
type PathsInput struct {
	ID   uint32 `path:"id" doc:"The website or app (site id); page paths are per website or app, so groups have none."`
	Body semantic.PathsQuery
}

// PathsOutput is the response of getPaths.
type PathsOutput struct {
	Body *semantic.Paths
}

const pathsDescription = "The page (or app screen) paths of the visits starting in a period, step by step: from the entry page " +
	"(default), from the visit's first pageview of start_page, or backwards from its first pageview of end_page. One path per visit; " +
	"reloads collapse and custom events are skipped. Per step the top `nodes` pages are kept and the rest folded into one other " +
	"node (page \"\", other true); links connect the nodes of a step to those of the next, and drop_off counts the paths that end at " +
	"a node (forward: the visit left; backward: it entered there). 2-10 steps, up to 92 days. Needs stats:read; aggregates only."

func registerPaths(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getPaths", Method: http.MethodPost, Path: "/api/v1/sites/{id}/paths",
		Summary: "Page paths (user flow)", Description: pathsDescription, Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *PathsInput) (*PathsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if s.Kind == sites.KindGroup {
			return nil, huma.Error400BadRequest("paths are per website or app: page paths of different websites do not mix")
		}
		if h.o.Paths == nil {
			return nil, huma.Error503ServiceUnavailable("paths are not available")
		}
		scope, err := h.querySites(ctx, []uint32{s.ID})
		if err != nil {
			return nil, err
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := h.o.Paths(ctx, scope, q)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "paths",
				Details: map[string]any{"site_ids": scope.SiteIDs}})
		}
		return &PathsOutput{Body: res}, nil
	})
}
