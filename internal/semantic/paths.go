package semantic

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Paths (Behavior › Paths): the page sequences of visits, step by step, as a Sankey. One path per visit: its
// pageviews (app screens) in order, reloads (the same page twice in a row) collapsed. A path starts at the visit's
// entry page, at its first pageview of start_page, or runs backwards from its first pageview of end_page. Per step
// the top values are kept and the rest folded into one "other" node; a path that ends at a step is its drop-off
// (forward: the visit left; backward: the visit entered there).

// Paths limits.
const (
	pathsMaxDays      = 92
	pathsDefaultSteps = 5
	PathsMinSteps     = 2
	PathsMaxSteps     = 10
	pathsDefaultNodes = 5
	// PathsMaxNodes caps the nodes kept per step (plus the other node).
	PathsMaxNodes = 20
)

// Path modes (Paths.Mode).
const (
	PathsEntry = "entry" // from the entry page
	PathsStart = "start" // from the first pageview of start_page
	PathsEnd   = "end"   // backwards from the first pageview of end_page
)

// PathsQuery asks for the page paths of a website or app.
type PathsQuery struct {
	From      string   `json:"from" doc:"First day, YYYY-MM-DD, inclusive: visits starting in the range." jsonschema:"First day, YYYY-MM-DD, inclusive (visits starting in the range)."`
	To        string   `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days." jsonschema:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone  string   `json:"timezone,omitempty" doc:"IANA timezone for day boundaries, default the site's." jsonschema:"IANA timezone for day boundaries, default the site's timezone."`
	StartPage string   `json:"start_page,omitempty" maxLength:"1024" doc:"Start the paths at the visit's first pageview of this page (a path, e.g. /pricing). Default: the entry page." jsonschema:"Start the paths at the visit's first pageview of this page path. Default: the entry page."`
	EndPage   string   `json:"end_page,omitempty" maxLength:"1024" doc:"Instead: the paths leading to the visit's first pageview of this page, read backwards (step 1 is this page). Not with start_page." jsonschema:"Instead of start_page: the paths leading to the visit's first pageview of this page, backwards (step 1 = this page, step 2 = the page before)."`
	Steps     int      `json:"steps,omitempty" doc:"Steps per path, 2-10; default 5." jsonschema:"Steps per path, 2-10, default 5."`
	Nodes     int      `json:"nodes,omitempty" doc:"Pages kept per step, the rest is folded into the other node; 1-20, default 5." jsonschema:"Pages kept per step (rest folded into other), 1-20, default 5."`
	Filters   []Filter `json:"filters,omitempty" doc:"Filters (AND, max 20). They select visits: event-level filters keep visits with a matching action and never remove single pageviews." jsonschema:"Filters (AND, max 20) as in query. They select visits and never remove single pageviews."`
}

// Paths are the steps of the paths of a period.
type Paths struct {
	Mode   string     `json:"mode" enum:"entry,start,end" doc:"entry (from the entry page), start (from start_page) or end (backwards from end_page)."`
	Page   string     `json:"page,omitempty" doc:"start_page or end_page."`
	Visits uint64     `json:"visits" doc:"Paths: visits starting in the period (with start or end: those that viewed the page)."`
	Steps  []PathStep `json:"steps" nullable:"false" doc:"Step 1 first; steps no path reaches are left out."`
}

// PathStep is one column of the Sankey.
type PathStep struct {
	Step    int        `json:"step"`
	Visits  uint64     `json:"visits" doc:"Paths that reach this step."`
	DropOff uint64     `json:"drop_off" doc:"Of those, paths that end here (forward: the visit left; backward: it entered here)."`
	Nodes   []PathNode `json:"nodes" nullable:"false" doc:"Most visits first, the other node last."`
	Links   []PathLink `json:"links" nullable:"false" doc:"To the next step, most visits first; empty on the last step."`
}

// PathNode is one page at one step.
type PathNode struct {
	Page    string `json:"page" doc:"The page path; empty for the other node."`
	Other   bool   `json:"other,omitempty" doc:"The pages of this step not kept, folded into one node."`
	Visits  uint64 `json:"visits"`
	DropOff uint64 `json:"drop_off" doc:"Paths that end at this node."`
}

// PathLink is the paths from a node to a node of the next step.
type PathLink struct {
	From   string `json:"from" doc:"Page at this step (empty: the other node)."`
	To     string `json:"to" doc:"Page at the next step (empty: the other node)."`
	Visits uint64 `json:"visits"`
}

// PathsFunc computes paths (Engine.Paths); querylimit wraps it.
type PathsFunc func(ctx context.Context, s Scope, q PathsQuery) (*Paths, error)

// pathsSQL is the paths query. %[1]s is the per-visit path subquery (column p: the visit's steps, step 1 first, one
// more than shown, so the last shown step knows whether the path goes on), %[2]d the nodes kept per step, %[3]d the
// steps shown. The scalar WITH reads the paths once to find the top pages per step; the main query reads them again
// and counts (step, node, continues, next node) with the rest folded into ” (= other).
const pathsSQL = `WITH (SELECT groupArray((step, v)) FROM (
  SELECT step, v FROM (%[1]s) ARRAY JOIN p AS v, arrayEnumerate(p) AS step WHERE v != '' AND step <= %[3]d
  GROUP BY step, v ORDER BY count() DESC, v LIMIT %[2]d BY step)) AS top
SELECT toUInt32(step), if(has(top, (step, v)), v, '') AS node, toUInt8(step < length(p)) AS more,
 if(more = 1 AND has(top, (toUInt32(step + 1), nv)), nv, '') AS next, count()
FROM (%[1]s) ARRAY JOIN p AS v, arrayEnumerate(p) AS step, arrayPushBack(arrayPopFront(p), '') AS nv
WHERE step <= %[3]d
GROUP BY step, node, more, next`

// compilePaths validates q and returns the paths SQL and its args.
//
// ponytail: computed per request from the raw pageviews of the period's visits (a day of neighbours on each side,
// like session mode: visits that started before the range are left out, one near its end is read whole), and the scalar subquery reads them a second time. A precomputed per-visit path column in
// the visits table is the upgrade if multi-month ranges on large sites hit the query timeout.
func (c *Catalog) compilePaths(orgID uint32, siteIDs []uint32, q PathsQuery) (string, []any, *Paths, error) {
	out := &Paths{Mode: PathsEntry, Steps: []PathStep{}}
	switch {
	case q.StartPage != "" && q.EndPage != "":
		return "", nil, nil, invalid("start_page and end_page exclude each other")
	case len(q.StartPage) > maxValueLen || len(q.EndPage) > maxValueLen:
		return "", nil, nil, invalid("start_page and end_page are paths of at most %d bytes", maxValueLen)
	case q.StartPage != "":
		out.Mode, out.Page = PathsStart, q.StartPage
	case q.EndPage != "":
		out.Mode, out.Page = PathsEnd, q.EndPage
	}
	steps, nodes := cmp.Or(q.Steps, pathsDefaultSteps), cmp.Or(q.Nodes, pathsDefaultNodes)
	if steps < PathsMinSteps || steps > PathsMaxSteps {
		return "", nil, nil, invalid("steps must be %d-%d", PathsMinSteps, PathsMaxSteps)
	}
	if nodes < 1 || nodes > PathsMaxNodes {
		return "", nil, nil, invalid("nodes must be 1-%d", PathsMaxNodes)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, pathsMaxDays)
	if err != nil {
		return "", nil, nil, err
	}
	scope, scopeArgs := eventScope(orgID, siteIDs, start.Add(-24*time.Hour), end.Add(24*time.Hour))
	where, args := []string{scope, "type = 'pageview'"}, slices.Clone(scopeArgs)
	if out.Page != "" { // only visits that viewed the page
		where = append(where, "session_id IN (SELECT session_id FROM events WHERE "+scope+" AND type = 'pageview' AND path = ?)")
		args = slices.Concat(args, scopeArgs, []any{out.Page})
	}
	fw, fargs, err := c.visitFilters(q.Filters, scope, scopeArgs)
	if err != nil {
		return "", nil, nil, err
	}
	where, args = append(where, fw...), append(args, fargs...)

	// Per visit: pageviews in order, reloads collapsed (d), cut to the mode's steps plus one (p: does the last go on?).
	n := strconv.Itoa(steps + 1)
	cut, keep := "arraySlice(d, 1, "+n+")", ""
	switch out.Mode {
	case PathsStart:
		cut, keep = "arraySlice(d, indexOf(d, ?), "+n+")", " WHERE has(d, ?)"
	case PathsEnd:
		cut, keep = "arraySlice(arrayReverse(arraySlice(d, 1, indexOf(d, ?))), 1, "+n+")", " WHERE has(d, ?)"
	}
	inner := "SELECT " + cut + " AS p FROM (SELECT arrayFilter((x, i) -> i = 1 OR x != raw[i - 1], raw, arrayEnumerate(raw)) AS d" +
		" FROM (SELECT arrayMap(x -> x.3, arraySort(groupArray((ts, event_id, path)))) AS raw FROM events WHERE " + strings.Join(where, " AND ") +
		" GROUP BY session_id HAVING min(ts) >= ? AND min(ts) < ?))" + keep
	innerArgs := slices.Concat(args, []any{start, end})
	if out.Page != "" {
		// Bind order: the cut's ? comes first in the text, the inner query next, the keep's ? last.
		innerArgs = slices.Concat([]any{out.Page}, innerArgs, []any{out.Page})
	}
	return fmt.Sprintf(pathsSQL, inner, nodes, steps), slices.Concat(innerArgs, innerArgs), out, nil
}

// pathRow is one result row of pathsSQL.
type pathRow struct {
	step       uint32
	node, next string
	more       bool
	n          uint64
}

// assemblePaths builds the steps from the rows; a path that goes on after the last shown step (steps) is no drop-off
// there and gets no link.
func assemblePaths(out *Paths, rows []pathRow, steps int) *Paths {
	type nk struct {
		step uint32
		node string
	}
	type lk struct {
		step     uint32
		from, to string
	}
	nodes := map[nk]*PathNode{}
	links := map[lk]uint64{}
	var last uint32
	for _, r := range rows {
		k := nk{r.step, r.node}
		nd := nodes[k]
		if nd == nil {
			nd = &PathNode{Page: r.node, Other: r.node == ""}
			nodes[k] = nd
		}
		nd.Visits += r.n
		switch {
		case r.more && int(r.step) < steps:
			links[lk{r.step, r.node, r.next}] += r.n
		case !r.more:
			nd.DropOff += r.n
		}
		last = max(last, r.step)
	}
	for s := uint32(1); s <= last; s++ {
		st := PathStep{Step: int(s), Nodes: []PathNode{}, Links: []PathLink{}}
		for k, nd := range nodes {
			if k.step == s {
				st.Nodes = append(st.Nodes, *nd)
				st.Visits += nd.Visits
				st.DropOff += nd.DropOff
			}
		}
		for k, v := range links {
			if k.step == s {
				st.Links = append(st.Links, PathLink{From: k.from, To: k.to, Visits: v})
			}
		}
		slices.SortFunc(st.Nodes, func(a, b PathNode) int { // the other node last
			return cmp.Or(cmp.Compare(boolInt(a.Other), boolInt(b.Other)), cmp.Compare(b.Visits, a.Visits), cmp.Compare(a.Page, b.Page))
		})
		slices.SortFunc(st.Links, func(a, b PathLink) int {
			return cmp.Or(cmp.Compare(b.Visits, a.Visits), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
		})
		out.Steps = append(out.Steps, st)
	}
	if len(out.Steps) > 0 {
		out.Visits = out.Steps[0].Visits
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Paths computes the page paths of the visits of s's sites (one website or app, already authorized).
func (e *Engine) Paths(ctx context.Context, s Scope, q PathsQuery) (*Paths, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if s.OrgID == 0 || len(s.SiteIDs) == 0 {
		return nil, invalid("site_ids is required")
	}
	if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters}); err != nil {
		return nil, err
	}
	CostOf(ctx).AddClasses(e.cat.classes(Query{Filters: q.Filters})...) // the mcp.tool_called entry's classes
	cat, err := e.rulesCatalog(ctx, s.OrgID, e.catalogFor(s.OrgID, Query{}), Query{Filters: q.Filters})
	if err != nil {
		return nil, err
	}
	sql, args, out, err := cat.compilePaths(s.OrgID, s.SiteIDs, q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	var rows []pathRow
	if err := e.scanRows(ctx, sql, args, func(scan func(...any) error) error {
		var r pathRow
		var more uint8
		if err := scan(&r.step, &r.node, &more, &r.next, &r.n); err != nil {
			return err
		}
		r.more = more == 1
		rows = append(rows, r)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("paths: %w", err)
	}
	return assemblePaths(out, rows, cmp.Or(q.Steps, pathsDefaultSteps)), nil
}
