package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// CalcSource lists an org's calculated metrics; get_catalog appends them to the metrics.
type CalcSource interface {
	ListCalculatedMetrics(ctx context.Context, orgID uint32) ([]sites.CalculatedMetric, error)
}

// EventPropsInput is the argument of list_event_props.
type EventPropsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Event  string `json:"event,omitempty" jsonschema:"Optional custom event name (values of the event_name dimension); empty lists the keys of all pageviews and custom events."`
}

// EventPropsOutput is the result of list_event_props.
type EventPropsOutput struct {
	Keys []semantic.PropKey `json:"keys"`
}

const eventPropsDescription = `List the custom property keys a site's pageviews and custom events carried in the last 30 days, most used first (top 50), optionally for one custom event.

Use a key as the dimension props.<key> in query (e.g. dimensions ["props.plan"] with filter event_name eq "signup"), as a goal or funnel condition, or, when it carries numbers, as the metrics sum:props.<key> and avg:props.<key>.` + untrustedNote

// addEventProps registers list_event_props when prop discovery is configured.
func (t tools) addEventProps(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.PropKeys == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_event_props", Title: "List custom property keys", Annotations: ann, Description: eventPropsDescription,
	}, t.listEventProps)
}

func (t tools) listEventProps(ctx context.Context, req *mcp.CallToolRequest, in EventPropsInput) (*mcp.CallToolResult, EventPropsOutput, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, EventPropsOutput{}, err
	}
	keys, err := t.o.PropKeys(ctx, semantic.Scope{OrgID: list[0].OrgID, SiteIDs: []uint32{in.SiteID}}, in.SiteID, in.Event)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, EventPropsOutput{}, err
	case err != nil:
		slog.ErrorContext(ctx, "list event props", "err", err)
		return nil, EventPropsOutput{}, errors.New("could not list properties")
	}
	for i := range keys {
		keys[i].Key = clean(keys[i].Key)
	}
	return nil, EventPropsOutput{Keys: keys}, nil
}
