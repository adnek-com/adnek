package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// DimensionStore lists the custom dimensions of one site of an org.
type DimensionStore interface {
	ListCustomDimensions(ctx context.Context, orgID, siteID uint32) ([]sites.CustomDimension, error)
}

// CustomDimensionsInput is the argument of list_custom_dimensions.
type CustomDimensionsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// CustomDimension is a custom dimension with the dimension id that query accepts for it.
type CustomDimension struct {
	sites.CustomDimension
	Dimension string `json:"dimension"`
}

// CustomDimensionsOutput is the result of list_custom_dimensions.
type CustomDimensionsOutput struct {
	Dimensions []CustomDimension `json:"dimensions"`
}

const customDimensionsDescription = `List the custom dimensions of a site: id, name, key (the custom property the tracker sends), scope, description, active, and the dimension id to use in query.

scope action: the property of each action, dimension props.<key> (event-level, combines with pageviews, events, visitors, visits). scope visit: the visit's first non-empty value, dimension visit_props.<key> (visit-level, combines with bounce_rate and avg_visit_duration too). Both work as filters and in segments, e.g. {"metrics":["visits","bounce_rate"],"dimensions":["visit_props.plan"]}. Inactive dimensions are hidden in the UI but still queryable.`

// addCustomDimensions registers list_custom_dimensions when a store is configured.
func (t tools) addCustomDimensions(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Dimensions == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_custom_dimensions", Title: "List custom dimensions", Annotations: ann, Description: customDimensionsDescription,
	}, t.listCustomDimensions)
}

func (t tools) listCustomDimensions(ctx context.Context, req *mcp.CallToolRequest, in CustomDimensionsInput) (*mcp.CallToolResult, CustomDimensionsOutput, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, CustomDimensionsOutput{}, err
	}
	dims, err := t.o.Dimensions.ListCustomDimensions(ctx, list[0].OrgID, in.SiteID)
	if err != nil {
		slog.ErrorContext(ctx, "list custom dimensions", "err", err)
		return nil, CustomDimensionsOutput{}, errors.New("could not list custom dimensions")
	}
	out := CustomDimensionsOutput{Dimensions: make([]CustomDimension, len(dims))}
	for i, d := range dims {
		out.Dimensions[i] = CustomDimension{CustomDimension: d, Dimension: d.DimensionID()}
	}
	return nil, out, nil
}
