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

// Site groups: list_site_groups and get_group_journeys.

// GroupReader lists an org's site groups (Postgres 00032).
type GroupReader interface {
	ListGroups(ctx context.Context, orgID uint32) ([]sites.Group, error)
	GetGroup(ctx context.Context, orgID, id uint32) (sites.Group, error)
}

// SiteGroupsOutput is the result of list_site_groups.
type SiteGroupsOutput struct {
	Groups []SiteGroupItem `json:"groups"`
}

// SiteGroupItem is one group: its members and identity mechanisms.
type SiteGroupItem struct {
	ID      uint32             `json:"id"`
	Name    string             `json:"name"`
	SiteIDs []uint32           `json:"site_ids"`
	Sharing sites.GroupSharing `json:"sharing"`
}

// GroupJourneysInput is the argument of get_group_journeys.
type GroupJourneysInput struct {
	GroupID    uint32 `json:"group_id" jsonschema:"Site group id from list_site_groups."`
	From       string `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To         string `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive (max 92 days)."`
	Timezone   string `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries, default UTC."`
	WindowDays int    `json:"window_days,omitempty" jsonschema:"Assisted conversions: days before a conversion that count, default 7, max 30."`
}

// GroupJourneysOutput is the result of get_group_journeys.
type GroupJourneysOutput struct {
	*semantic.GroupJourneys
	Estimated bool `json:"estimated"`
}

const groupJourneysDescription = `Journeys of people across the sites of a site group (sites that share visitor identity by opt-in, see list_site_groups): people across the group (deduplicated) vs. site_visitors (the sum per site) and multi_site (people on 2+ sites); flows (from → to site: people and steps, consecutive visits of one person); assists (conversions on "to" whose visitor visited "from" within window_days before) and per site conversions/assisted.

Use it for "how many blog readers later bought in the shop", "do people move between our sites", "which site assists conversions on another". estimated = true means cookieless ids are joined (same network and browser, same UTC day only): say the figures are estimates. Needs read access to every member.`

func (t tools) addGroups(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Groups == nil || t.o.GroupJourneys == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_site_groups", Title: "List site groups", Annotations: ann,
		Description: "Site groups of your organization whose sites you can all read: id, name, member site_ids and which identity mechanisms are on (cookieless: estimated, same day only; consented: cross-domain links; user_ids). Use the id in get_group_journeys." + untrustedNote,
	}, t.listSiteGroups)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_group_journeys", Title: "Journeys across a site group", Annotations: ann, Description: groupJourneysDescription,
	}, t.getGroupJourneys)
}

func (t tools) readsAll(ctx context.Context, p authz.Principal, ids []uint32) bool {
	list, err := t.o.Sites.SitesByIDs(ctx, ids)
	if err != nil || len(list) != len(ids) {
		return false
	}
	for _, s := range list {
		if !authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
			return false
		}
	}
	return true
}

func (t tools) listSiteGroups(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, SiteGroupsOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, SiteGroupsOutput{}, err
	}
	list, err := t.o.Groups.ListGroups(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "list site groups", "err", err)
		return nil, SiteGroupsOutput{}, errors.New("could not list site groups")
	}
	out := SiteGroupsOutput{Groups: []SiteGroupItem{}}
	for _, g := range list {
		if t.readsAll(ctx, p, g.SiteIDs) {
			out.Groups = append(out.Groups, SiteGroupItem{ID: g.ID, Name: clean(g.Name), SiteIDs: g.SiteIDs, Sharing: g.Sharing})
		}
	}
	tr, err := untrustedResult(out, []string{"name"}) // group names are written by org members
	return tr, out, err
}

func (t tools) getGroupJourneys(ctx context.Context, req *mcp.CallToolRequest, in GroupJourneysInput) (*mcp.CallToolResult, GroupJourneysOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, GroupJourneysOutput{}, err
	}
	g, err := t.o.Groups.GetGroup(ctx, p.OrgID, in.GroupID)
	if errors.Is(err, sites.ErrGroupNotFound) || (err == nil && !t.readsAll(ctx, p, g.SiteIDs)) {
		return nil, GroupJourneysOutput{}, errors.New("site group not found or not readable in full; call list_site_groups")
	}
	if err != nil {
		slog.ErrorContext(ctx, "get site group", "err", err)
		return nil, GroupJourneysOutput{}, errors.New("could not load the site group")
	}
	res, err := t.o.GroupJourneys(ctx, g.OrgID, g.SiteIDs, semantic.JourneysQuery{From: in.From, To: in.To, Timezone: in.Timezone, WindowDays: in.WindowDays})
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, GroupJourneysOutput{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, GroupJourneysOutput{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "group journeys", "err", err)
		return nil, GroupJourneysOutput{}, errors.New("group journeys failed")
	}
	return nil, GroupJourneysOutput{GroupJourneys: res, Estimated: g.Sharing.Cookieless}, nil
}
