package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// maxTransitionItems caps the items per group for MCP clients (compact results; REST allows 50).
const maxTransitionItems = 20

// TransitionsInput is the argument of get_transitions.
type TransitionsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	semantic.TransitionsQuery
}

const transitionsDescription = `How visitors move through one page: where its pageviews came from and where they went next, for a date range.

- site_id: from list_sites; a group reports the aggregate of its members. page: a path such as "/pricing" (values of the page dimension in query).
- from / to: inclusive dates YYYY-MM-DD (max 366 days); timezone: IANA, default the site's.
- filters: optional, as in query; they select visits (event-level filters keep visits with a matching action and never remove single actions). Visitor-level dimensions (such as user_id) need visits:read on the site and are refused on a group.
- limit: items per group (default 10, max 20).

Returns {page, pageviews, previous:[group], next:[group]}; group = {kind, channel?, count, share, items:[{value,count,share}], others, others_count}.
previous kinds: page (previous pageview; the same path = reload), site_search (item = keyword), entrance (the visit started on the page; one group per channel, items = referrer hosts or campaign names).
next kinds: page, site_search, outlink (items = hosts), download (items = file URLs), exit.
Each side adds up to pageviews; share = count / pageviews (0-1). Custom events are skipped; the next step is the first pageview, outlink or download after the page.` + untrustedNote

func (t tools) getTransitions(ctx context.Context, req *mcp.CallToolRequest, in TransitionsInput) (*mcp.CallToolResult, semantic.Transitions, error) {
	p, site, scope, err := t.aggScope(ctx, req, in.SiteID) // a group: its members, aggregates only
	if err != nil {
		return nil, semantic.Transitions{}, err
	}
	if site.Kind != sites.KindGroup {
		scope.VisitorLevel = authz.VisitorLevel(p, authz.Site(site.OrgID, site.ID, site.VisitorLogEnabled))
	}
	q := in.TransitionsQuery
	q.Limit = min(q.Limit, maxTransitionItems)
	if q.Timezone == "" {
		q.Timezone = site.Timezone
	}
	res, err := t.o.Transitions(ctx, scope, q)
	if err != nil {
		return nil, semantic.Transitions{}, toolError(ctx, "transitions", err)
	}
	t.auditFilters(ctx, p, scope, "transitions", q.Filters)
	out := semantic.Transitions{Page: clean(res.Page), Pageviews: res.Pageviews, Previous: cleanGroups(res.Previous), Next: cleanGroups(res.Next)}
	return nil, out, nil
}

// cleanGroups copies groups with cleaned item values (paths, hosts, keywords and URLs are visitor-supplied).
func cleanGroups(in []semantic.TransitionGroup) []semantic.TransitionGroup {
	out := make([]semantic.TransitionGroup, len(in))
	for i, g := range in {
		g.Items = append([]semantic.TransitionItem{}, g.Items...)
		for j := range g.Items {
			g.Items[j].Value = clean(g.Items[j].Value)
		}
		out[i] = g
	}
	return out
}
