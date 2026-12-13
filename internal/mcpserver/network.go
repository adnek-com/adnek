package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// OwnWebsiteTrafficInput is the argument of get_own_website_traffic.
type OwnWebsiteTrafficInput struct {
	SiteIDs  []uint32 `json:"site_ids,omitempty" jsonschema:"Optional: the websites and apps (site ids from list_sites; a group stands for its members); default: every one you can read."`
	From     string   `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string   `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string   `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries, default UTC."`
}

// OwnWebsiteTrafficOutput is the result of get_own_website_traffic (the REST API's getOwnWebsiteTraffic).
type OwnWebsiteTrafficOutput struct {
	Nodes []api.NetworkSiteNode  `json:"nodes"`
	Edges []semantic.NetworkEdge `json:"edges"`
}

const ownWebsiteTrafficDescription = `How your own websites and apps send visitors to each other: visits per website or app (site_id), visits that arrived from another website or app of the organization (by referrer; the own_websites channel in query), the goal conversions of those visits on the target, outlink clicks from one to another, and click_through_rate (visits from→to divided by the visits of from, percent).

Use it when asked how a blog feeds a shop, which website sends the most traffic to another, or whether cross-links work. Websites and apps outside site_ids or that you cannot read appear only together as site 0 ("Other websites and apps"). list_sites also shows the features that are on for each.` + untrustedNote

func (t tools) addNetwork(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_own_website_traffic", Title: "Traffic between own websites", Annotations: ann, Description: ownWebsiteTrafficDescription,
	}, t.getOwnWebsiteTraffic)
}

func (t tools) getOwnWebsiteTraffic(ctx context.Context, req *mcp.CallToolRequest, in OwnWebsiteTrafficInput) (*mcp.CallToolResult, OwnWebsiteTrafficOutput, error) {
	ids := in.SiteIDs
	if len(ids) == 0 { // every site of the token's org the caller may query
		p, err := principal(req)
		if err != nil {
			return nil, OwnWebsiteTrafficOutput{}, err
		}
		list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "list sites", "err", err)
			return nil, OwnWebsiteTrafficOutput{}, errors.New("could not list sites")
		}
		for _, s := range list {
			if authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
				ids = append(ids, s.ID)
			}
		}
		if len(ids) == 0 {
			return nil, OwnWebsiteTrafficOutput{}, errors.New("no sites to read; call list_sites")
		}
	}
	p, list, err := t.sites(ctx, req, authz.StatsRead, ids...)
	if err != nil {
		return nil, OwnWebsiteTrafficOutput{}, err
	}
	if list, _, err = t.expand(ctx, p, list); err != nil {
		return nil, OwnWebsiteTrafficOutput{}, err
	}
	scope := semantic.Scope{OrgID: list[0].OrgID}
	for _, s := range list {
		scope.SiteIDs = append(scope.SiteIDs, s.ID)
	}
	nodes, edges, err := api.OwnWebsiteTraffic(ctx, t.o.Engine, t.o.Sites, scope, in.From, in.To, in.Timezone)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, OwnWebsiteTrafficOutput{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, OwnWebsiteTrafficOutput{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "own website traffic", "err", err)
		return nil, OwnWebsiteTrafficOutput{}, errors.New("own website traffic failed")
	}
	for i := range nodes {
		nodes[i].Name = clean(nodes[i].Name)
	}
	out := OwnWebsiteTrafficOutput{Nodes: nodes, Edges: edges}
	tr, err := untrustedResult(out, []string{"name"}) // site names are written by org members
	return tr, out, err
}
