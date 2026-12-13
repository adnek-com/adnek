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

// Site groups: list_site_groups, get_group_journeys, list_group_funnels and run_group_funnel.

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
	t.addGroupFunnels(srv, ann)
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
	g, err := t.readableGroup(ctx, req, in.GroupID)
	if err != nil {
		return nil, GroupJourneysOutput{}, err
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

// GroupFunnelReader reads the saved cross-site funnels of a site group (Postgres 00045).
type GroupFunnelReader interface {
	ListGroupFunnels(ctx context.Context, orgID, groupID uint32) ([]sites.GroupFunnel, error)
	GetGroupFunnel(ctx context.Context, orgID, groupID uint32, id int64) (sites.GroupFunnel, error)
}

// GroupFunnelsInput is the argument of list_group_funnels.
type GroupFunnelsInput struct {
	GroupID uint32 `json:"group_id" jsonschema:"Site group id from list_site_groups."`
}

// GroupFunnelsOutput is the result of list_group_funnels.
type GroupFunnelsOutput struct {
	Funnels []sites.GroupFunnel `json:"funnels"`
}

// RunGroupFunnelInput is the argument of run_group_funnel.
type RunGroupFunnelInput struct {
	GroupID    uint32                  `json:"group_id" jsonschema:"Site group id from list_site_groups."`
	FunnelID   int64                   `json:"funnel_id,omitempty" jsonschema:"A saved funnel from list_group_funnels; or give steps instead."`
	Steps      []sites.GroupFunnelStep `json:"steps,omitempty" jsonschema:"Instead of funnel_id: 2-10 ordered steps, each {site_id (a member), path (optional prefix) or goal_id (optional goal of that site), label (optional)}."`
	From       string                  `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To         string                  `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive (max 92 days)."`
	Timezone   string                  `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries, default UTC."`
	WindowDays int                     `json:"window_days,omitempty" jsonschema:"With steps: all steps within this many days of the first, default 7, max 30. A saved funnel uses its own."`
}

// RunGroupFunnelOutput is the result of run_group_funnel.
type RunGroupFunnelOutput struct {
	*semantic.GroupFunnelResult
	Estimated bool `json:"estimated"`
}

const listGroupFunnelsDescription = `List the saved cross-site funnels of a site group: id, name, steps (ordered; each a member site_id with an optional path prefix or goal_id of that site, and an optional label) and window_days (all steps within that many days of the first). Run one with run_group_funnel.`

const runGroupFunnelDescription = `Run a cross-site funnel of a site group for a date range: how many people did the steps in order, joined across the group's sites by visitor id (see list_site_groups).

- group_id: from list_site_groups; funnel_id: a saved funnel from list_group_funnels, or steps for an ad-hoc funnel.
- from / to: inclusive dates YYYY-MM-DD, at most 92 days; timezone: IANA, default UTC.

Use it for "how many blog readers bought in the shop within a week". Returns {steps:[{site_id, path?, goal_id?, label?, people, rate (percent of step 1, rounded)}], estimated}. Compute shares from people. estimated = true means cookieless ids are joined (same network and browser, same day only): say the figures are estimates. Needs read access to every member.`

func (t tools) addGroupFunnels(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Groups == nil || t.o.GroupFunnels == nil || t.o.GroupFunnel == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_group_funnels", Title: "List cross-site funnels", Annotations: ann, Description: listGroupFunnelsDescription + untrustedNote,
	}, t.listGroupFunnels)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "run_group_funnel", Title: "Run a cross-site funnel", Annotations: ann, Description: runGroupFunnelDescription + untrustedNote,
	}, t.runGroupFunnel)
}

// readableGroup loads a group of the caller's org whose members it can all read.
func (t tools) readableGroup(ctx context.Context, req *mcp.CallToolRequest, id uint32) (sites.Group, error) {
	p, err := principal(req)
	if err != nil {
		return sites.Group{}, err
	}
	g, err := t.o.Groups.GetGroup(ctx, p.OrgID, id)
	if errors.Is(err, sites.ErrGroupNotFound) || (err == nil && !t.readsAll(ctx, p, g.SiteIDs)) {
		return g, errors.New("site group not found or not readable in full; call list_site_groups")
	}
	if err != nil {
		slog.ErrorContext(ctx, "get site group", "err", err)
		return g, errors.New("could not load the site group")
	}
	return g, nil
}

func (t tools) listGroupFunnels(ctx context.Context, req *mcp.CallToolRequest, in GroupFunnelsInput) (*mcp.CallToolResult, GroupFunnelsOutput, error) {
	g, err := t.readableGroup(ctx, req, in.GroupID)
	if err != nil {
		return nil, GroupFunnelsOutput{}, err
	}
	list, err := t.o.GroupFunnels.ListGroupFunnels(ctx, g.OrgID, g.ID)
	if err != nil {
		slog.ErrorContext(ctx, "list group funnels", "err", err)
		return nil, GroupFunnelsOutput{}, errors.New("could not list cross-site funnels")
	}
	for i := range list { // names and labels are written by org members
		list[i].Name, list[i].Steps = clean(list[i].Name), cleanSteps(list[i].Steps)
	}
	out := GroupFunnelsOutput{Funnels: list}
	tr, err := untrustedResult(out, []string{"name", "label"})
	return tr, out, err
}

func (t tools) runGroupFunnel(ctx context.Context, req *mcp.CallToolRequest, in RunGroupFunnelInput) (*mcp.CallToolResult, RunGroupFunnelOutput, error) {
	g, err := t.readableGroup(ctx, req, in.GroupID)
	if err != nil {
		return nil, RunGroupFunnelOutput{}, err
	}
	q := semantic.GroupFunnelQuery{From: in.From, To: in.To, Timezone: in.Timezone, WindowDays: in.WindowDays, Steps: in.Steps}
	switch {
	case (in.FunnelID != 0) == (len(in.Steps) > 0):
		return nil, RunGroupFunnelOutput{}, errors.New("give either funnel_id or steps")
	case in.FunnelID != 0:
		f, err := t.o.GroupFunnels.GetGroupFunnel(ctx, g.OrgID, g.ID, in.FunnelID)
		if errors.Is(err, sites.ErrFunnelNotFound) {
			return nil, RunGroupFunnelOutput{}, errors.New("funnel not found in this group (see list_group_funnels)")
		} else if err != nil {
			slog.ErrorContext(ctx, "get group funnel", "err", err)
			return nil, RunGroupFunnelOutput{}, errors.New("could not load the funnel")
		}
		q.Steps, q.WindowDays = f.Steps, f.WindowDays
	}
	res, err := t.o.GroupFunnel(ctx, g.OrgID, g.SiteIDs, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, RunGroupFunnelOutput{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, RunGroupFunnelOutput{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "group funnel", "err", err)
		return nil, RunGroupFunnelOutput{}, errors.New("cross-site funnel failed")
	}
	for i := range res.Steps {
		res.Steps[i].Label, res.Steps[i].Path = clean(res.Steps[i].Label), clean(res.Steps[i].Path)
	}
	out := RunGroupFunnelOutput{GroupFunnelResult: res, Estimated: g.Sharing.Cookieless}
	tr, err := untrustedResult(out, []string{"label", "path"})
	return tr, out, err
}

func cleanSteps(in []sites.GroupFunnelStep) []sites.GroupFunnelStep {
	out := make([]sites.GroupFunnelStep, len(in))
	for i, s := range in {
		s.Label, s.Path = clean(s.Label), clean(s.Path)
		out[i] = s
	}
	return out
}
