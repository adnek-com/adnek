package semantic

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Transitions limits.
const (
	transitionsMaxDays      = 366
	transitionsDefaultLimit = 10
	// TransitionsMaxLimit caps the listed items per group.
	TransitionsMaxLimit = 50
)

// TransitionsQuery asks where visitors came from before a page and where they went next.
type TransitionsQuery struct {
	Page     string   `json:"page" minLength:"1" maxLength:"1024" doc:"Focus page path, e.g. /pricing (the page dimension)." jsonschema:"Focus page path, e.g. /pricing (a value of the page dimension)."`
	From     string   `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string   `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 366 days." jsonschema:"Last day, YYYY-MM-DD, inclusive. Max range 366 days."`
	Timezone string   `json:"timezone,omitempty" doc:"IANA timezone for day boundaries, default the site's." jsonschema:"IANA timezone for day boundaries, default the site's timezone."`
	Filters  []Filter `json:"filters,omitempty" doc:"Filters (AND, max 20). They select visits: event-level filters keep visits with a matching action (page/url/title: a matching pageview; negative ops: visits without one) and never remove single actions." jsonschema:"Filters (AND, max 20) as in query. They select visits: event-level filters keep visits with a matching action (negative ops: visits without one) and never remove single actions."`
	Limit    int      `json:"limit,omitempty" doc:"Max items per group, default 10, max 50." jsonschema:"Max items per group, default 10, max 50."`
}

// Transitions are the steps before and after the pageviews of one page. Each side adds up to Pageviews.
type Transitions struct {
	Page      string            `json:"page"`
	Pageviews uint64            `json:"pageviews" doc:"Pageviews of the page in the period (visits selected by the filters). Previous and next each add up to it."`
	Previous  []TransitionGroup `json:"previous" nullable:"false" doc:"Where the pageviews came from: previous pages, site searches and entrances (one group per channel)."`
	Next      []TransitionGroup `json:"next" nullable:"false" doc:"Where they went next: pages, site searches, outlinks, downloads and exits."`
}

// TransitionGroup is one kind of step (and channel, for entrances) with its top items.
type TransitionGroup struct {
	Kind        string           `json:"kind" enum:"page,site_search,entrance,outlink,download,exit"`
	Channel     string           `json:"channel,omitempty" doc:"Entrances only: the visit's channel (direct, search, social, ai_assistant, campaign, email, other_websites, own_websites)."`
	Count       uint64           `json:"count"`
	Share       float64          `json:"share" doc:"count / pageviews (0-1, 4 decimals)."`
	Items       []TransitionItem `json:"items" nullable:"false" doc:"Top values: page paths, site-search keywords, referrer hosts (campaign and email entrances: campaign name), outlink hosts or download URLs. Empty for exits."`
	Others      uint64           `json:"others" doc:"Steps of this group not listed in items."`
	OthersCount uint64           `json:"others_count" doc:"Distinct values folded into others."`
}

// TransitionItem is one value of a group.
type TransitionItem struct {
	Value string  `json:"value"`
	Count uint64  `json:"count"`
	Share float64 `json:"share" doc:"count / pageviews (0-1, 4 decimals)."`
}

// TransitionsFunc computes transitions (Engine.Transitions); querylimit wraps it.
type TransitionsFunc func(ctx context.Context, s Scope, q TransitionsQuery) (*Transitions, error)

// Order of the groups on each side; entrances follow by count.
var transitionKinds = map[string]int{"page": 0, "site_search": 1, "entrance": 2, "outlink": 3, "download": 4, "exit": 5}

// transitionsSQL is the transitions query. %[1]s is the WHERE of the read events, %[2]s the focus condition,
// %[3]d the item limit (validated), %[4]s the channel expression (network-aware, Catalog.channelColumn).
//
// The inner query reads the navigation actions (pageviews, outlinks, downloads; custom events are transparent) of
// the visits that contain the focus page, and for every action its previous pageview (anyLast over the preceding
// rows skips the NULLs of non-pageviews) and its next navigation action (leadInFrame; ” = none = exit). The
// middle query keeps the focus pageviews and turns each into one previous and one next step, so both sides add
// up to the focus pageviews. The outer query counts steps per (side, kind, channel, value), adds the group totals
// (window functions run before LIMIT BY) and keeps the top values per group.
const transitionsSQL = `SELECT side, kind, sub, key, n, sum(n) OVER (PARTITION BY side, kind, sub) AS total,
 count() OVER (PARTITION BY side, kind, sub) AS distinct_keys
FROM (
 SELECT s.1 AS side, s.2 AS kind, s.3 AS sub, s.4 AS key, count() AS n
 FROM (
  SELECT arrayJoin([
    ('previous', multiIf(entered, 'entrance', prev_search != '', 'site_search', 'page'),
     if(entered, if(ch = '', 'direct', ch), ''),
     multiIf(entered, multiIf(ch IN ('campaign', 'email'), utm_campaign, ch = 'direct', '', referrer_host), prev_search != '', prev_search, prev_path)),
    ('next', multiIf(next_type = '', 'exit', next_type = 'outlink', 'outlink', next_type = 'download', 'download', next_search != '', 'site_search', 'page'),
     '',
     multiIf(next_type = 'outlink', if(domainWithoutWWW(next_name) = '', next_name, domainWithoutWWW(next_name)),
       next_type = 'download', next_name, next_search != '', next_search, next_path))
   ]) AS s
  FROM (
   SELECT type, path, ts, toString(%[4]s) AS ch, referrer_host, utm_campaign,
    anyLast(if(type = 'pageview', path, NULL)) OVER before AS prev,
    anyLast(if(type = 'pageview', props['search'], NULL)) OVER before AS prev_s,
    prev IS NULL AS entered, ifNull(prev, '') AS prev_path, ifNull(prev_s, '') AS prev_search,
    toString(leadInFrame(type) OVER seq) AS next_type, leadInFrame(path) OVER seq AS next_path,
    leadInFrame(name) OVER seq AS next_name, leadInFrame(props['search']) OVER seq AS next_search
   FROM events
   WHERE %[1]s
   WINDOW before AS (PARTITION BY session_id ORDER BY ts, event_id ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING),
    seq AS (PARTITION BY session_id ORDER BY ts, event_id ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING)
  )
  WHERE %[2]s
 )
 GROUP BY side, kind, sub, key
)
ORDER BY n DESC, key
LIMIT %[3]d BY side, kind, sub`

// compileTransitions validates q and returns the transitions SQL and its args.
//
// ponytail: computed per request with window functions over the raw events of the visits that contain the page
// (a day of neighbours around the range, like session mode; visits longer than that are clipped). A precomputed
// transitions table (page → next page per day, filled by a materialized view) is the upgrade when pages with
// millions of monthly pageviews hit the query timeout. Like reports it reads without FINAL: a redelivered batch
// can add a "same page" step until the ReplacingMergeTree merge.
func (c *Catalog) compileTransitions(orgID uint32, siteIDs []uint32, q TransitionsQuery) (string, []any, error) {
	if q.Page == "" || len(q.Page) > maxValueLen {
		return "", nil, invalid("page must be a path of 1-%d bytes", maxValueLen)
	}
	if len(q.Filters) > maxFilters {
		return "", nil, invalid("at most %d filters", maxFilters)
	}
	limit := q.Limit
	if limit == 0 {
		limit = transitionsDefaultLimit
	}
	if limit < 0 || limit > TransitionsMaxLimit {
		return "", nil, invalid("limit must be 1-%d", TransitionsMaxLimit)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, transitionsMaxDays)
	if err != nil {
		return "", nil, err
	}
	scope, scopeArgs := eventScope(orgID, siteIDs, start.Add(-24*time.Hour), end.Add(24*time.Hour))
	focusScope, focusArgs := eventScope(orgID, siteIDs, start, end)

	where := []string{scope, "type IN ('pageview', 'outlink', 'download')",
		"session_id IN (SELECT session_id FROM events WHERE " + focusScope + " AND type = 'pageview' AND path = ?)"}
	args := slices.Concat(scopeArgs, focusArgs, []any{q.Page})
	// Filters select visits, never single actions (removing actions would invent transitions).
	fw, fargs, err := c.visitFilters(q.Filters, scope, scopeArgs)
	if err != nil {
		return "", nil, err
	}
	where, args = append(where, fw...), append(args, fargs...)
	focus := "type = 'pageview' AND path = ? AND ts >= ? AND ts < ?"
	sql := fmt.Sprintf(transitionsSQL, strings.Join(where, " AND "), focus, limit, c.channelColumn())
	return sql, slices.Concat(args, []any{q.Page, start, end}), nil
}

// transitionRow is one result row of transitionsSQL.
type transitionRow struct {
	side, kind, sub, key string
	n, total, keys       uint64
}

// assembleTransitions groups the rows into the two sides. Items with an empty value (direct entrances, unknown
// referrers, exits) are not listed and count as others.
func assembleTransitions(page string, rows []transitionRow) *Transitions {
	out := &Transitions{Page: page, Previous: []TransitionGroup{}, Next: []TransitionGroup{}}
	type gk struct{ side, kind, sub string }
	groups := map[gk]*TransitionGroup{}
	var order []gk
	for _, r := range rows {
		k := gk{r.side, r.kind, r.sub}
		g := groups[k]
		if g == nil {
			g = &TransitionGroup{Kind: r.kind, Channel: r.sub, Count: r.total, Items: []TransitionItem{}, Others: r.total, OthersCount: r.keys}
			groups[k] = g
			order = append(order, k)
			if r.side == "next" {
				out.Pageviews += r.total
			}
		}
		if r.key == "" || r.kind == "exit" {
			continue
		}
		g.Items = append(g.Items, TransitionItem{Value: r.key, Count: r.n})
		g.Others -= r.n
		g.OthersCount--
	}
	share := func(n uint64) float64 {
		if out.Pageviews == 0 {
			return 0
		}
		return math.Round(float64(n)/float64(out.Pageviews)*1e4) / 1e4
	}
	for _, k := range order {
		g := groups[k]
		g.Share = share(g.Count)
		for i := range g.Items {
			g.Items[i].Share = share(g.Items[i].Count)
		}
		if k.side == "next" {
			out.Next = append(out.Next, *g)
		} else {
			out.Previous = append(out.Previous, *g)
		}
	}
	byKind := func(a, b TransitionGroup) int {
		return cmp.Or(cmp.Compare(transitionKinds[a.Kind], transitionKinds[b.Kind]), cmp.Compare(b.Count, a.Count), cmp.Compare(a.Channel, b.Channel))
	}
	slices.SortFunc(out.Previous, byKind)
	slices.SortFunc(out.Next, byKind)
	return out
}

// Transitions computes the previous and next steps of the pageviews of q.Page on the scope's sites. As in Paths, a
// visitor-level filter needs s.VisitorLevel and the filters obey s's data-class restrictions.
func (e *Engine) Transitions(ctx context.Context, s Scope, q TransitionsQuery) (*Transitions, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if s.OrgID == 0 || len(s.SiteIDs) == 0 {
		return nil, invalid("site_ids is required")
	}
	if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters}); err != nil {
		return nil, err
	}
	CostOf(ctx).AddClasses(e.cat.classes(Query{Filters: q.Filters})...) // the mcp.tool_called entry's classes
	sql, args, err := e.catalogFor(s.OrgID, Query{}).compileTransitions(s.OrgID, s.SiteIDs, q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("transitions query: %w", err)
	}
	defer rows.Close()
	var list []transitionRow
	for rows.Next() {
		var r transitionRow
		if err := rows.Scan(&r.side, &r.kind, &r.sub, &r.key, &r.n, &r.total, &r.keys); err != nil {
			return nil, fmt.Errorf("transitions scan: %w", err)
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("transitions rows: %w", err)
	}
	return assembleTransitions(q.Page, list), nil
}
