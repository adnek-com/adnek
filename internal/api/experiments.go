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

// ExperimentsInput is the request of runExperiments.
type ExperimentsInput struct {
	ID   uint32 `path:"id" doc:"The website or app (site id); groups have no goals of their own."`
	Body semantic.ExperimentsQuery
}

// ExperimentsOutput is the response of runExperiments.
type ExperimentsOutput struct {
	Body *semantic.ExperimentsResult
}

func registerExperiments(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "runExperiments", Method: http.MethodPost, Path: "/api/v1/sites/{id}/experiments",
		Summary: "Experiments (A/B variants)",
		Description: "Per experiment (the custom property exp_<name> on pageviews or events, its value the variant), the " +
			"visits, visitors, conversions and conversion rate of one goal per variant, the uplift against the control " +
			"(the variant named control, else the first by name) and a two-sided two-proportion z-test. A visit belongs to " +
			"its first variant. Below min_visits visits or min_conversions conversions in a variant or the control the " +
			"status is insufficient_data. Needs stats:read; aggregates only.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ExperimentsInput) (*ExperimentsOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if s.Kind == sites.KindGroup {
			return nil, huma.Error400BadRequest("experiments are per website or app: a group has no goals of its own")
		}
		if h.o.Experiments == nil {
			return nil, huma.Error503ServiceUnavailable("experiments are not available")
		}
		scope, err := h.querySites(ctx, []uint32{s.ID})
		if err != nil {
			return nil, err
		}
		q := in.Body
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		res, err := h.o.Experiments(ctx, scope, q)
		if err != nil {
			return nil, h.funnelQueryError(ctx, "experiments", err)
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "experiments",
				Details: map[string]any{"site_ids": scope.SiteIDs}})
		}
		return &ExperimentsOutput{Body: res}, nil
	})
}
