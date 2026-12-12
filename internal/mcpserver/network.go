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

// SiteNetworkInput is the argument of get_site_network.
type SiteNetworkInput struct {
	SiteIDs  []uint32 `json:"site_ids,omitempty" jsonschema:"Optional site ids from list_sites (a roll-up stands for its members); default: every site you can read."`
	From     string   `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string   `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string   `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries, default UTC."`
}

// SiteNetworkOutput is the result of get_site_network (the REST API's getSiteNetwork).
type SiteNetworkOutput struct {
	Nodes []api.NetworkSiteNode  `json:"nodes"`
	Edges []semantic.NetworkEdge `json:"edges"`
}

const siteNetworkDescription = `How your own sites send visitors to each other (the site network): visits per site, visits that arrived from another site of the organization (by referrer; the own_network channel in query), the goal conversions of those visits on the target site, outlink clicks from one site to another, and click_through_rate (visits from→to divided by the visits of from, percent).

Use it when asked how a blog feeds a shop, which site sends the most traffic to another, or whether cross-links work. Sites outside site_ids or that you cannot read appear only together as site 0 ("Other sites"). list_sites also shows each site's modules (feature areas that are on).` + untrustedNote

func (t tools) addNetwork(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_site_network", Title: "Traffic between your own sites", Annotations: ann, Description: siteNetworkDescription,
	}, t.getSiteNetwork)
}

func (t tools) getSiteNetwork(ctx context.Context, req *mcp.CallToolRequest, in SiteNetworkInput) (*mcp.CallToolResult, SiteNetworkOutput, error) {
	ids := in.SiteIDs
	if len(ids) == 0 { // every site of the token's org the caller may query
		p, err := principal(req)
		if err != nil {
			return nil, SiteNetworkOutput{}, err
		}
		list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "list sites", "err", err)
			return nil, SiteNetworkOutput{}, errors.New("could not list sites")
		}
		for _, s := range list {
			if authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
				ids = append(ids, s.ID)
			}
		}
		if len(ids) == 0 {
			return nil, SiteNetworkOutput{}, errors.New("no sites to read; call list_sites")
		}
	}
	p, list, err := t.sites(ctx, req, authz.StatsRead, ids...)
	if err != nil {
		return nil, SiteNetworkOutput{}, err
	}
	if list, _, err = t.expand(ctx, p, list); err != nil {
		return nil, SiteNetworkOutput{}, err
	}
	scope := semantic.Scope{OrgID: list[0].OrgID}
	for _, s := range list {
		scope.SiteIDs = append(scope.SiteIDs, s.ID)
	}
	nodes, edges, err := api.SiteNetwork(ctx, t.o.Engine, t.o.Sites, scope, in.From, in.To, in.Timezone)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, SiteNetworkOutput{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, SiteNetworkOutput{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "site network", "err", err)
		return nil, SiteNetworkOutput{}, errors.New("site network failed")
	}
	for i := range nodes {
		nodes[i].Name = clean(nodes[i].Name)
	}
	out := SiteNetworkOutput{Nodes: nodes, Edges: edges}
	tr, err := untrustedResult(out, []string{"name"}) // site names are written by org members
	return tr, out, err
}
