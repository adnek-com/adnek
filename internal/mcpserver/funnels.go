package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// FunnelStore reads the funnels of one site of an org.
type FunnelStore interface {
	ListFunnelsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Funnel, error)
	GetFunnel(ctx context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error)
}

// FunnelsInput is the argument of list_funnels.
type FunnelsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// FunnelsOutput is the result of list_funnels.
type FunnelsOutput struct {
	Funnels []sites.Funnel `json:"funnels"`
}

// RunFunnelInput is the argument of run_funnel.
type RunFunnelInput struct {
	SiteID   uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	FunnelID int64  `json:"funnel_id" jsonschema:"Funnel id from list_funnels."`
	semantic.FunnelRun
}

const listFunnelsDescription = `List the funnels of a website, app or group: id, name, steps (ordered; type path_equals, path_starts_with, path_contains, path_matches (* = any characters), event_name (optional conditions on custom properties) or goal_id, value, optional label, and on a group optional site_id: the member the step happens on)
, mode (same_visit counts visits; across_visits counts visitors within window_seconds), window_seconds (0 = the whole visit), strict_order (each step must be the next pageview) and archived.

Funnels are evaluated on stored events at query time, so they cover the whole history (also before the funnel was created). Run one with run_funnel.`

const runFunnelDescription = `Run a funnel of a website, app or group for a date range: how many visits (or visitors) reached each step in order, and where they dropped off.

On a group (kind group in list_sites) steps may happen on different members (site_id); across_visits then counts people joined by the organization's cross-site visitors setting. With that setting off each member's visitors are counted apart, so steps on different members do not chain: say so when such a funnel shows no completions.

- site_id: from list_sites; funnel_id: from list_funnels.
- from / to: inclusive dates YYYY-MM-DD; timezone: IANA, default the site's.
- filters: optional, as in query; they select visits (never single actions).
- breakdown: optional visit-level dimension (channel, device_type, country, entry_page, ...): the funnel per value, top 10 by entered.
- compare: optional {from, to}: the same funnel for a comparison period, returned as previous.

Returns {unit (visits|visitors), from, to, total (all visits or visitors after filters), steps:[{type, value, label, count, visitors, from_previous, from_first, drop_off}], breakdown?:[{value, total, counts:[per step]}], previous?}.
Rates are fractions 0-1; step 1's from_previous is entered / total, its drop_off total - entered.` + untrustedNote

// addFunnels registers list_funnels and run_funnel when funnels are configured.
func (t tools) addFunnels(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Funnels == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_funnels", Title: "List funnels", Annotations: ann, Description: listFunnelsDescription,
	}, t.listFunnels)
	if t.o.RunFunnel != nil {
		mcp.AddTool(srv, &mcp.Tool{
			Name: "run_funnel", Title: "Run a funnel", Annotations: ann, Description: runFunnelDescription,
		}, t.runFunnel)
	}
}

func (t tools) listFunnels(ctx context.Context, req *mcp.CallToolRequest, in FunnelsInput) (*mcp.CallToolResult, FunnelsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, FunnelsOutput{}, err
	}
	if _, _, err := t.expand(ctx, p, list); err != nil { // a group: every member readable
		return nil, FunnelsOutput{}, err
	}
	funnels, err := t.o.Funnels.ListFunnelsBySite(ctx, list[0].OrgID, in.SiteID)
	if err != nil {
		slog.ErrorContext(ctx, "list funnels", "err", err)
		return nil, FunnelsOutput{}, errors.New("could not list funnels")
	}
	return nil, FunnelsOutput{Funnels: funnels}, nil
}

func (t tools) runFunnel(ctx context.Context, req *mcp.CallToolRequest, in RunFunnelInput) (*mcp.CallToolResult, semantic.FunnelResult, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, semantic.FunnelResult{}, err
	}
	s := list[0]
	f, err := t.o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, in.FunnelID)
	if errors.Is(err, sites.ErrFunnelNotFound) {
		return nil, semantic.FunnelResult{}, errors.New("funnel not found on this site (see list_funnels)")
	} else if err != nil {
		slog.ErrorContext(ctx, "get funnel", "err", err)
		return nil, semantic.FunnelResult{}, errors.New("could not load the funnel")
	}
	q := in.FunnelRun
	if q.Timezone == "" {
		q.Timezone = s.Timezone
	}
	scope := semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID},
		VisitorLevel: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))}
	members, group, err := t.expand(ctx, p, list) // a group: its members, aggregates only
	if err != nil {
		return nil, semantic.FunnelResult{}, err
	}
	if group {
		scope.SiteIDs, scope.VisitorLevel = nil, false
		for _, m := range members {
			scope.SiteIDs = append(scope.SiteIDs, m.ID)
		}
		q.PerSite = !t.crossSite(ctx, s.OrgID).Any()
	}
	res, err := t.o.RunFunnel(ctx, scope, f.FunnelDefinition, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy), errors.Is(err, semantic.ErrVisitorLevel):
		return nil, semantic.FunnelResult{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, semantic.FunnelResult{}, errors.New("query timed out; narrow the date range or add filters")
	case err != nil:
		slog.ErrorContext(ctx, "funnel", "err", err)
		return nil, semantic.FunnelResult{}, errors.New("funnel failed")
	}
	check := semantic.Query{Filters: q.Filters}
	if q.Breakdown != "" {
		check.Dimensions = []string{q.Breakdown}
	}
	if t.o.Catalog.VisitorLevel(check) { // every visitor-data access is audited, as in REST
		t.audit(ctx, p, audit.Event{OrgID: s.OrgID, Action: "visits.read", TargetType: "funnel",
			Details: map[string]any{"site_ids": scope.SiteIDs, "via": "mcp"}})
	}
	out := *res
	out.Breakdown = append([]semantic.FunnelBreakdownRow(nil), res.Breakdown...)
	for i := range out.Breakdown { // breakdown values (entry pages, referrer-derived fields) are visitor-supplied
		out.Breakdown[i].Value = clean(out.Breakdown[i].Value)
	}
	tr, err := untrustedResult(out, []string{"breakdown"})
	return tr, out, err
}
