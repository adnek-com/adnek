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

// get_journeys: person-level figures of a group, joined by the visitor ids the org's cross-site visitors setting
// shares.

// CrossSiteReader reads an organization's cross-site visitors setting (Postgres 00070).
type CrossSiteReader interface {
	OrgCrossSite(ctx context.Context, orgID uint32) (sites.OrgCrossSite, error)
}

// JourneysInput is the argument of get_journeys.
type JourneysInput struct {
	SiteID     uint32 `json:"site_id" jsonschema:"The group (site_id of kind group from list_sites, e.g. the one with all = true)."`
	From       string `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To         string `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive (max 92 days)."`
	Timezone   string `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries, default the group's."`
	WindowDays int    `json:"window_days,omitempty" jsonschema:"Assisted conversions: days before a conversion that count, default 7, max 30."`
}

// JourneysOutput is the result of get_journeys.
type JourneysOutput struct {
	*semantic.Journeys
	Estimated bool `json:"estimated"`
}

const journeysDescription = `Journeys of people across the websites and apps of a group (site_id of kind group from list_sites): people across the group (deduplicated by visitor id) vs. site_visitors (the sum per member) and multi_site (people on 2+ members); flows (from → to site: people and steps, consecutive visits of one person); assists (conversions on "to" whose visitor visited "from" within window_days before) and per member conversions/assisted.

Use it for "how many blog readers later bought in the shop", "do people move between our websites", "which website assists conversions on another". People are only joined when the organization recognizes visitors across websites and apps (cross_site = true); with cross_site = false say that people are counted once per website or app. estimated = true means cookieless ids are joined (same network and browser, same day only): say the figures are estimates. Needs read access to every member.`

func (t tools) addJourneys(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Journeys == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_journeys", Title: "Journeys across a group", Annotations: ann, Description: journeysDescription,
	}, t.getJourneys)
}

func (t tools) getJourneys(ctx context.Context, req *mcp.CallToolRequest, in JourneysInput) (*mcp.CallToolResult, JourneysOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, JourneysOutput{}, err
	}
	g := list[0]
	if g.Kind != sites.KindGroup {
		return nil, JourneysOutput{}, errors.New("site_id must be a group (kind group in list_sites): journeys run across a group's websites and apps")
	}
	members, _, err := t.expand(ctx, p, list)
	if err != nil {
		return nil, JourneysOutput{}, err
	}
	ids := make([]uint32, len(members))
	for i, m := range members {
		ids[i] = m.ID
	}
	tz := in.Timezone
	if tz == "" {
		tz = g.Timezone
	}
	res, err := t.o.Journeys(ctx, g.OrgID, ids, semantic.JourneysQuery{From: in.From, To: in.To, Timezone: tz, WindowDays: in.WindowDays})
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, JourneysOutput{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, JourneysOutput{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "journeys", "err", err)
		return nil, JourneysOutput{}, errors.New("journeys failed")
	}
	v := t.crossSite(ctx, g.OrgID)
	res.CrossSite = v.Any()
	return nil, JourneysOutput{Journeys: res, Estimated: v.Cookieless}, nil
}

// crossSite returns org orgID's mechanisms (all off without a reader or on errors, the stricter reading).
func (t tools) crossSite(ctx context.Context, orgID uint32) sites.CrossSiteVisitors {
	if t.o.CrossSite == nil {
		return sites.CrossSiteVisitors{}
	}
	v, err := t.o.CrossSite.OrgCrossSite(ctx, orgID)
	if err != nil {
		slog.WarnContext(ctx, "org cross-site visitors", "err", err)
	}
	return v.CrossSiteVisitors
}
