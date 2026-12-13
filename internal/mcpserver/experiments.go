package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/semantic"
)

// get_experiments: A/B variants compared on one goal (semantic.Engine.Experiments), aggregates only.

const experimentsDescription = `A/B experiments of a website or app: per experiment (the custom property exp_<name>, its value the variant) the visits, visitors, conversions and conversion rate of one goal per variant, the uplift against the control and a two-sided two-proportion z-test.

- site_id: a website or app from list_sites (not a group). goal_id: from list_goals (required).
- experiment: one experiment by name (without exp_); default every experiment seen in the range, most used first (max 10).
- from / to: inclusive dates YYYY-MM-DD; timezone default the site's. filters as in query; they select the visits compared.

The unit is the visit: a visit counts for the first variant it carried and converts once. Returns {goal_id, min_visits, min_conversions, alpha, experiments:[{name, property, visits, variants:[{variant, control?, visits, visitors, conversions, conversion_rate, uplift?, p_value?, status}]}]}. status: control, insufficient_data (fewer than min_visits visits or min_conversions conversions in the variant or the control), not_significant or significant (p_value < alpha). Say that each variant is tested on its own without a correction for several variants or for looking repeatedly, so decide the sample size before reading a result; uplift is relative (0.12 = 12 % higher). adnek assigns no variants.` + untrustedNote

func (t tools) addExperiments(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Experiments != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "get_experiments", Title: "A/B experiments", Annotations: ann, Description: experimentsDescription}, t.getExperiments)
	}
}

func (t tools) getExperiments(ctx context.Context, req *mcp.CallToolRequest, in ExperimentsInput) (*mcp.CallToolResult, semantic.ExperimentsResult, error) {
	p, site, scope, err := t.websiteScope(ctx, req, in.SiteID, "experiments")
	if err != nil {
		return nil, semantic.ExperimentsResult{}, err
	}
	q := in.ExperimentsQuery
	if q.Timezone == "" {
		q.Timezone = site.Timezone
	}
	res, err := t.o.Experiments(ctx, scope, q)
	if err != nil {
		return nil, semantic.ExperimentsResult{}, reportError(ctx, "experiments", err)
	}
	t.auditFilters(ctx, p, scope, "experiments", q.Filters)
	out := *res
	out.Experiments = make([]semantic.Experiment, len(res.Experiments))
	for i, x := range res.Experiments { // variant values are sent with the visitor's events
		x.Name, x.Property = clean(x.Name), clean(x.Property)
		x.Variants = append([]semantic.ExperimentVariant{}, x.Variants...)
		for j := range x.Variants {
			x.Variants[j].Variant = clean(x.Variants[j].Variant)
		}
		out.Experiments[i] = x
	}
	tr, err := untrustedResult(out, []string{"experiments"})
	return tr, out, err
}

// ExperimentsInput is the argument of get_experiments.
type ExperimentsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites); not a group."`
	semantic.ExperimentsQuery
}
