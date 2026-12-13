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

// get_paths (semantic.Engine.Paths): per-website report on a Scope, aggregates only; a visitor-level filter needs
// visits:read and is audited. websiteScope, reportError and auditFilters are shared with get_experiments.

// PathsInput is the argument of get_paths.
type PathsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites); not a group."`
	semantic.PathsQuery
}

const pathsDescription = `Page paths (user flow) of a website or app: the sequences of pages (app screens) visitors viewed, step by step, for the visits starting in a date range.

- site_id: a website or app from list_sites (groups have no paths: page paths are per website).
- Modes: default from the entry page; start_page: from the visit's first pageview of that path ("what do people do after /pricing"); end_page: backwards from its first pageview of that path ("how do people reach /checkout"; step 1 = end_page, step 2 = the page before, ...).
- steps: 2-10 (default 5). nodes: pages kept per step, 1-20 (default 5); the rest of a step is one other node (page "", other true).
- from / to: inclusive dates YYYY-MM-DD (max 92 days); timezone default the site's. filters as in query; they select visits.

Returns {mode, page?, visits, steps:[{step, visits, drop_off, nodes:[{page, other?, visits, drop_off}], links:[{from, to, visits}]}]}. One path per visit; reloads (the same page twice in a row) collapse and custom events are skipped. links go from a node of this step to a node of the next ("" = the other node). drop_off = paths ending at the node: forward the visit left there, backward (end_page) the visit entered there. visits of a step = paths reaching it.` + untrustedNote

func (t tools) addPaths(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Paths != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "get_paths", Title: "Page paths (user flow)", Annotations: ann, Description: pathsDescription}, t.getPaths)
	}
}

// websiteScope authorizes one website or app (not a group) for stats:read and returns its scope.
func (t tools) websiteScope(ctx context.Context, req *mcp.CallToolRequest, siteID uint32, what string) (authz.Principal, sites.Site, semantic.Scope, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, siteID)
	if err != nil {
		return p, sites.Site{}, semantic.Scope{}, err
	}
	s := list[0]
	if s.Kind == sites.KindGroup {
		return p, s, semantic.Scope{}, errors.New(what + " are per website or app: pass a website or app, not a group")
	}
	return p, s, semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID},
		VisitorLevel: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))}, nil
}

// reportError maps a report's engine error to the tool error; the visitor-data read is audited after a success.
func reportError(ctx context.Context, what string, err error) error {
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy), errors.Is(err, semantic.ErrVisitorLevel):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("query timed out; narrow the date range or add filters")
	}
	slog.ErrorContext(ctx, what, "err", err)
	return errors.New(what + " failed")
}

func (t tools) auditFilters(ctx context.Context, p authz.Principal, s semantic.Scope, target string, filters []semantic.Filter) {
	if t.o.Catalog.VisitorLevel(semantic.Query{Filters: filters}) { // every visitor-data access is audited, as in REST
		t.audit(ctx, p, audit.Event{OrgID: s.OrgID, Action: "visits.read", TargetType: target,
			Details: map[string]any{"site_ids": s.SiteIDs, "via": "mcp"}})
	}
}

func (t tools) getPaths(ctx context.Context, req *mcp.CallToolRequest, in PathsInput) (*mcp.CallToolResult, semantic.Paths, error) {
	p, site, scope, err := t.websiteScope(ctx, req, in.SiteID, "paths")
	if err != nil {
		return nil, semantic.Paths{}, err
	}
	q := in.PathsQuery
	if q.Timezone == "" {
		q.Timezone = site.Timezone
	}
	res, err := t.o.Paths(ctx, scope, q)
	if err != nil {
		return nil, semantic.Paths{}, reportError(ctx, "paths", err)
	}
	t.auditFilters(ctx, p, scope, "paths", q.Filters)
	out := *res
	out.Page = clean(out.Page)
	out.Steps = make([]semantic.PathStep, len(res.Steps))
	for i, st := range res.Steps { // page paths are visitor-supplied
		st.Nodes, st.Links = append([]semantic.PathNode{}, st.Nodes...), append([]semantic.PathLink{}, st.Links...)
		for j := range st.Nodes {
			st.Nodes[j].Page = clean(st.Nodes[j].Page)
		}
		for j := range st.Links {
			st.Links[j].From, st.Links[j].To = clean(st.Links[j].From), clean(st.Links[j].To)
		}
		out.Steps[i] = st
	}
	tr, err := untrustedResult(out, []string{"page", "steps"})
	return tr, out, err
}
