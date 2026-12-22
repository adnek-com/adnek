package semantic

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Funnel limits.
const (
	// FunnelBreakdownLimit caps the breakdown rows of a funnel run.
	FunnelBreakdownLimit = 10
	// FunnelMinMedian is the fewest tries a median time is reported for (below it the value is noise and could
	// describe single visits).
	FunnelMinMedian = 5
	// FunnelBatchMax caps the funnels of one batch run.
	FunnelBatchMax = 50
)

// FunnelPeriod is a day range of a funnel comparison.
type FunnelPeriod struct {
	From string `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To   string `json:"to" doc:"Last day, YYYY-MM-DD, inclusive." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
}

// FunnelRun asks for the figures of a funnel definition in a period.
type FunnelRun struct {
	From      string        `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To        string        `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 3660 days." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone  string        `json:"timezone,omitempty" doc:"IANA timezone for day boundaries, default the site's." jsonschema:"IANA timezone for day boundaries, default the site's timezone."`
	Filters   []Filter      `json:"filters,omitempty" doc:"Filters (AND, max 20). They select visits: event-level filters keep visits with a matching action (negative ops: visits without one) and never remove single actions." jsonschema:"Filters (AND, max 20) as in query. They select visits and never remove single actions."`
	Breakdown string        `json:"breakdown,omitempty" doc:"Optional visit-level dimension (channel, device_type, country, entry_page, ...): figures per value of the try's first action, top 10 by entered." jsonschema:"Optional visit-level dimension id (channel, device_type, country, entry_page, ...) to split the funnel by; top 10 values."`
	Compare   *FunnelPeriod `json:"compare,omitempty" doc:"Optional comparison period; its figures are returned in previous." jsonschema:"Optional comparison period {from, to}; returned as previous."`
	// PerSite counts each member's visitors separately on a group (set by the API when the org shares no visitor
	// identity across sites): a person is (site_id, visitor_id), so steps on different members never chain.
	PerSite bool `json:"-"`
}

// FunnelStepResult is the figures of one step.
type FunnelStepResult struct {
	sites.FunnelStep
	Count        uint64  `json:"count" doc:"Tries (visits, or visitors with across_visits) that reached this step."`
	Visitors     uint64  `json:"visitors" doc:"Unique visitors among them."`
	FromPrevious float64 `json:"from_previous" doc:"count / count of the previous step (0-1); step 1: entered / total."`
	FromFirst    float64 `json:"from_first" doc:"count / count of step 1 (0-1)."`
	DropOff      uint64  `json:"drop_off" doc:"Count of the previous step (step 1: total) minus count."`
	// MedianSecondsToNext is null on the last step and when fewer than FunnelMinMedian tries reached the next step.
	MedianSecondsToNext *float64 `json:"median_seconds_to_next" doc:"Median seconds from this step to the next one, over the tries that reached the next step; null on the last step or with fewer than 5 such tries."`
}

// FunnelBreakdownRow is the funnel of one breakdown value.
type FunnelBreakdownRow struct {
	Value  string   `json:"value"`
	Total  uint64   `json:"total" doc:"Tries with this value."`
	Counts []uint64 `json:"counts" nullable:"false" doc:"Count per step, in step order."`
}

// FunnelFigures are the figures of a funnel in one period.
type FunnelFigures struct {
	From  string             `json:"from"`
	To    string             `json:"to"`
	Total uint64             `json:"total" doc:"All tries in the period after filters (visits starting in it, or visitors active in it)."`
	Steps []FunnelStepResult `json:"steps" nullable:"false"`
	// MedianSecondsToComplete is null with fewer than FunnelMinMedian completions.
	MedianSecondsToComplete *float64 `json:"median_seconds_to_complete" doc:"Median seconds from the first to the last step over completed tries; null with fewer than 5."`
}

// FunnelResult is a computed funnel.
type FunnelResult struct {
	Unit string `json:"unit" enum:"visits,visitors" doc:"What count means: visits (same_visit) or visitors (across_visits)."`
	FunnelFigures
	Breakdown []FunnelBreakdownRow `json:"breakdown,omitempty" doc:"Per value of the breakdown dimension, top 10 by entered."`
	Previous  *FunnelFigures       `json:"previous,omitempty" doc:"The comparison period (no breakdown)."`
}

// FunnelFunc computes a funnel (Engine.Funnel); querylimit wraps it.
type FunnelFunc func(ctx context.Context, s Scope, def sites.FunnelDefinition, q FunnelRun) (*FunnelResult, error)

// funnelFold returns the arrayFold expression that folds the sorted actions arr of one try (tuples of (ts in ms,
// event_id, step bitmask)) into the tuple (highest step reached, chain state, step times).
//
// The state per step is the best chain that has reached it: untimed its start time (-1 = none), timed the times of
// all its steps (empty = none). Every action reads only the previous state, so it advances each chain by at most one
// step (one action never counts for two steps). A chain starting later replaces an older one (later starts leave
// more room in the window). Strict: an action that does not extend a chain breaks it. Timed folds also keep the step
// times of the first chain that reached the try's highest step (element 3), for the median times between steps;
// untimed folds leave element 3 empty and cost less (the funnel list).
func funnelFold(n int, windowMs int64, strict, timed bool, arr string) string {
	steps := "range(1, " + strconv.Itoa(n+1) + ")"
	if !timed {
		win := "1"
		if windowMs > 0 {
			win = "e.1 - acc.2[i - 1] <= " + strconv.FormatInt(windowMs, 10)
		}
		keep := "acc.2[i]"
		if strict {
			keep = "toInt64(-1)"
		}
		next := fmt.Sprintf("arrayMap(i -> if(bitTest(e.3, i - 1), if(i = 1, e.1, if(acc.2[i - 1] >= 0 AND %s, acc.2[i - 1], %s)), %s), %s)",
			win, keep, keep, steps)
		return fmt.Sprintf("arrayFold((acc, e) -> (greatest(acc.1, arrayMax(arrayMap((s, i) -> if(s >= 0, i, 0), %[1]s, %[2]s))), %[1]s, acc.3), "+
			"%[3]s, (toUInt8(0), arrayWithConstant(%[4]d, toInt64(-1)), emptyArrayInt64()))", next, steps, arr, n)
	}
	win := "1"
	if windowMs > 0 {
		win = "e.1 - acc.2[i - 1][1] <= " + strconv.FormatInt(windowMs, 10)
	}
	keep := "acc.2[i]"
	if strict {
		keep = "emptyArrayInt64()"
	}
	next := fmt.Sprintf("arrayMap(i -> if(bitTest(e.3, i - 1), if(i = 1, [e.1], if(notEmpty(acc.2[i - 1]) AND %s, arrayPushBack(acc.2[i - 1], e.1), %s)), %s), %s)",
		win, keep, keep, steps)
	// arrayMap over one-element arrays binds the next state (nx) and its level (lv) once instead of repeating them.
	return fmt.Sprintf("arrayFold((acc, e) -> arrayMap(nx -> arrayMap(lv -> (greatest(acc.1, lv), nx, if(lv > acc.1, nx[lv], acc.3)), "+
		"[toUInt8(arrayMax(arrayMap((c, i) -> if(notEmpty(c), i, 0), nx, %[2]s)))])[1], [%[1]s])[1], "+
		"%[3]s, (toUInt8(0), arrayWithConstant(%[4]d, emptyArrayInt64()), emptyArrayInt64()))", next, steps, arr, n)
}

// stepCondition returns the trusted condition matching one action of step s (bound args) on the funnel's sites ids
// (one website or app, or a group's members): on the step's site_id, else on any of ids.
func stepCondition(ids []uint32, i int, s sites.FunnelStep, goals []sites.Goal, scope string, scopeArgs []any) (string, []any, error) {
	on := ids
	if s.SiteID != 0 {
		if !slices.Contains(ids, s.SiteID) {
			return "", nil, invalid("step %d: site %d is not in this group (see list_sites)", i+1, s.SiteID)
		}
		on = []uint32{s.SiteID}
	}
	if s.Type != sites.StepGoal {
		conds := make([]string, len(on))
		var args []any
		for k, id := range on {
			c, a := goalCondition(sites.Goal{SiteID: id, MatchType: s.Type, MatchValue: s.Value, Conditions: s.Conditions}, scope, scopeArgs)
			conds[k], args = c, append(args, a...)
		}
		if len(conds) == 1 {
			return conds[0], args, nil
		}
		return "(" + strings.Join(conds, " OR ") + ")", args, nil
	}
	id, _ := strconv.ParseInt(s.Value, 10, 64)
	j := slices.IndexFunc(goals, func(g sites.Goal) bool { return g.ID == id && slices.Contains(on, g.SiteID) })
	if j < 0 {
		return "", nil, invalid("step %d: unknown goal %d for this site (see list_goals)", i+1, id)
	}
	c, a := goalCondition(goals[j], scope, scopeArgs)
	return c, a, nil
}

// visitFilters compiles filters that select visits (funnels, transitions, paths, retention, the visits log,
// recordings): visit-level ones are row conditions (constant within a visit), event-level ones select visits with
// (or, negated, without) a matching action among the events of scope, a page-scoped dimension a matching pageview.
// They never remove single actions. Dimensions computed per visit at query time (engagement) have no row column and
// are refused.
func (c *Catalog) visitFilters(filters []Filter, scope string, scopeArgs []any) ([]string, []any, error) {
	if len(filters) > maxFilters {
		return nil, nil, invalid("at most %d filters", maxFilters)
	}
	var where []string
	var args []any
	for _, f := range filters {
		d, cond, fargs, err := c.filterSQL(f, scope, scopeArgs)
		if err != nil {
			return nil, nil, err
		}
		if d.visit != "" {
			return nil, nil, invalid("filter %q is computed per visit and works in reports only, not here", f.Dimension)
		}
		if d.session {
			where, args = append(where, cond), append(args, fargs...)
			continue
		}
		in := "IN"
		if pos, neg := negated[f.Op]; neg {
			in, cond = "NOT IN", condition(d.column, pos, len(f.Values))
		} else if d.page {
			cond = "type = 'pageview' AND " + cond
		}
		where = append(where, "session_id "+in+" (SELECT session_id FROM events WHERE "+scope+" AND "+cond+")")
		args = slices.Concat(args, scopeArgs, fargs)
	}
	return where, args, nil
}

// compiledFunnel is a funnel query and what scanning its result needs.
type compiledFunnel struct {
	sql       string
	args      []any
	breakdown bool
}

// funnelQuantile is the aggregate of the median times between steps.
// ponytail: exact median per step (memory grows with the reaching tries); quantileTDigestIf is the cheaper
// approximation if multi-month funnels on very large sites hit the memory limit.
const funnelQuantile = "quantileExactIf(0.5)"

// funnelMask returns the expression of the bitmask of the steps of def one action matches (bit i = step i+1).
func funnelMask(ids []uint32, def sites.FunnelDefinition, goals []sites.Goal, scope string, scopeArgs []any) (string, []any, error) {
	var bits []string
	var args []any
	for i, s := range def.Steps {
		cond, a, err := stepCondition(ids, i, s, goals, scope, scopeArgs)
		if err != nil {
			return "", nil, err
		}
		bits = append(bits, fmt.Sprintf("if(%s, %d, 0)", cond, 1<<i))
		args = append(args, a...)
	}
	return "toUInt16(" + strings.Join(bits, " + ") + ")", args, nil
}

// funnelArr is the sorted (ts in ms, event_id, mask) actions of one try that def's fold reads: actions matching a
// step, and in strict mode every pageview (other pageviews break a strict chain; custom events that are no step stay
// invisible).
func funnelArr(mask string, strict bool) string {
	keep := mask + " > 0"
	if strict {
		keep += " OR type = 'pageview'"
	}
	return "arraySort(groupArrayIf((toUnixTimestamp64Milli(ts), event_id, " + mask + "), " + keep + "))"
}

// funnelTries is the source of one funnel mode: the WHERE of the events read, the try key and the HAVING that keeps
// tries of the period, with their args. same_visit: visits starting in [start, end), their actions read a day around
// it; across_visits: each visitor's actions inside the range. Filters select visits (visitFilters).
func (c *Catalog) funnelTries(orgID uint32, ids []uint32, mode string, start, end time.Time, filters []Filter) (where string, args []any, group, having string, havingArgs []any, err error) {
	wide, wideArgs := eventScope(orgID, ids, start.Add(-24*time.Hour), end.Add(24*time.Hour))
	scope, scopeArgs := wide, wideArgs
	group, having, havingArgs = "session_id", " HAVING first >= ? AND first < ?", []any{start, end}
	if mode == sites.FunnelAcrossVisits {
		scope, scopeArgs = eventScope(orgID, ids, start, end)
		group, having, havingArgs = "vk", "", nil
	}
	fw, fargs, err := c.visitFilters(filters, wide, wideArgs)
	if err != nil {
		return "", nil, "", "", nil, err
	}
	return strings.Join(append([]string{scope}, fw...), " AND "), slices.Concat(scopeArgs, fargs), group, having, havingArgs, nil
}

// compileFunnel compiles def over [from, to] for one site. def must be validated.
//
// Shape: the inner query reads the try's events with a bitmask of the steps each action matches; the middle query
// folds each try's sorted actions into the highest step reached and the step times of its chain (funnelFold); the
// outer query counts tries per step (and per breakdown value) and takes the median times between steps.
//
// ponytail: computed per request, one GROUP BY per visit (or visitor) over the range's raw events, like session mode.
// A pre-aggregated funnel table is the upgrade if multi-month funnels on very large sites hit the query timeout.
func (c *Catalog) compileFunnel(orgID uint32, ids []uint32, perSite bool, def sites.FunnelDefinition, goals []sites.Goal, from, to, tz string,
	filters []Filter, breakdown string) (*compiledFunnel, error) {
	start, end, _, _, err := parsePeriod(from, to, tz, maxRangeDays)
	if err != nil {
		return nil, err
	}
	var dimCol string
	if breakdown != "" {
		d, a, ok := c.dimension(breakdown)
		if !ok || !d.session || d.agg != "" || d.visit != "" || len(a) > 0 {
			return nil, invalid("breakdown must be a visit-level dimension such as channel, device_type, country or entry_page")
		}
		dimCol = d.column
	}
	n := len(def.Steps)
	gs, gsArgs := eventScope(orgID, ids, start.Add(-24*time.Hour), end.Add(24*time.Hour)) // visit goals
	mask, maskArgs, err := funnelMask(ids, def, goals, gs, gsArgs)
	if err != nil {
		return nil, err
	}
	where, whereArgs, group, having, havingArgs, err := c.funnelTries(orgID, ids, def.Mode, start, end, filters)
	if err != nil {
		return nil, err
	}
	dimSel, dimAgg, outerDim := "", "", ""
	if dimCol != "" {
		dimSel, dimAgg, outerDim = ", "+dimCol+" AS dim", ", argMin(dim, ts) AS d", "d, "
	}
	fold := funnelFold(n, int64(def.WindowSeconds)*1000, def.StrictOrder, true, funnelArr("mask", def.StrictOrder))
	counts, visitors, medians := make([]string, n), make([]string, n), make([]string, n)
	for k := range n {
		counts[k] = fmt.Sprintf("countIf(level >= %d)", k+1)
		visitors[k] = fmt.Sprintf("uniqIf(vis, level >= %d)", k+1)
		if k < n-1 { // step k+1 to k+2
			medians[k] = fmt.Sprintf("%s(toFloat64(times[%d] - times[%d]), level >= %d)", funnelQuantile, k+2, k+1, k+2)
		}
	}
	medians[n-1] = fmt.Sprintf("%s(toFloat64(times[%d] - times[1]), level >= %d)", funnelQuantile, n, n) // to completion
	sql := "SELECT " + outerDim + "count() AS total, [" + strings.Join(counts, ", ") + "] AS counts, [" + strings.Join(visitors, ", ") +
		"] AS visitors, [" + strings.Join(medians, ", ") + "] AS medians" +
		" FROM (SELECT " + group + " AS grp, any(vk) AS vis, min(ts) AS first" + dimAgg + ", " + fold + " AS f, f.1 AS level, f.3 AS times" +
		" FROM (SELECT session_id, " + visitorKey(perSite) + " AS vk, ts, event_id, type, " + mask + " AS mask" + dimSel +
		" FROM events WHERE " + where + ") GROUP BY grp" + having + ")"
	args := slices.Concat(maskArgs, whereArgs, havingArgs)
	if dimCol != "" {
		sql += " GROUP BY d WITH TOTALS ORDER BY counts[1] DESC, total DESC, d LIMIT " + strconv.Itoa(FunnelBreakdownLimit)
	}
	return &compiledFunnel{sql: sql, args: args, breakdown: dimCol != ""}, nil
}

// funnelRow is one result row (or the totals row) of a funnel query.
type funnelRow struct {
	d                string
	total            uint64
	counts, visitors []uint64
	medians          []float64 // ms; per step to the next, the last to completion
}

// assembleFunnel turns the overall row into step results.
func assembleFunnel(def sites.FunnelDefinition, from, to string, all funnelRow, breakdown []funnelRow) *FunnelResult {
	ratio := func(a, b uint64) float64 {
		if b == 0 {
			return 0
		}
		return math.Round(float64(a)/float64(b)*1e4) / 1e4
	}
	res := &FunnelResult{Unit: "visits", FunnelFigures: FunnelFigures{From: from, To: to, Total: all.total, Steps: make([]FunnelStepResult, len(def.Steps))}}
	if def.Mode == sites.FunnelAcrossVisits {
		res.Unit = "visitors"
	}
	at := func(xs []uint64, i int) uint64 {
		if i < len(xs) {
			return xs[i]
		}
		return 0
	}
	// median is the median time of index i in seconds (0.1 s), nil unless at least FunnelMinMedian tries reached.
	median := func(i int, reached uint64) *float64 {
		if i >= len(all.medians) || reached < FunnelMinMedian || math.IsNaN(all.medians[i]) {
			return nil
		}
		v := math.Round(all.medians[i]/100) / 10
		return &v
	}
	n := len(def.Steps)
	prev := all.total
	for i, s := range def.Steps {
		c := at(all.counts, i)
		res.Steps[i] = FunnelStepResult{FunnelStep: s, Count: c, Visitors: at(all.visitors, i),
			FromPrevious: ratio(c, prev), FromFirst: ratio(c, at(all.counts, 0)), DropOff: prev - min(c, prev)}
		if i < n-1 {
			res.Steps[i].MedianSecondsToNext = median(i, at(all.counts, i+1))
		}
		prev = c
	}
	res.MedianSecondsToComplete = median(n-1, at(all.counts, n-1))
	for _, r := range breakdown {
		res.Breakdown = append(res.Breakdown, FunnelBreakdownRow{Value: r.d, Total: r.total, Counts: r.counts})
	}
	return res
}

// Funnel computes def for one site within the authorized scope s (filters and breakdown may not use visitor-level
// dimensions without s.VisitorLevel). Invalid definitions, filters and periods wrap ErrInvalidQuery.
func (e *Engine) Funnel(ctx context.Context, s Scope, def sites.FunnelDefinition, q FunnelRun) (*FunnelResult, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	check := Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters}
	if q.Breakdown != "" {
		check.Dimensions = []string{q.Breakdown}
	}
	if err := e.cat.check(s, check); err != nil {
		return nil, err
	}
	if c := q.Compare; c != nil { // the comparison period obeys the scope's limits too (max_range_days)
		if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: c.From, To: c.To, Timezone: q.Timezone, Filters: q.Filters}); err != nil {
			return nil, err
		}
	}
	def.Steps = slices.Clone(def.Steps) // Validate trims in place: never touch the caller's slice
	if err := def.Validate(); err != nil {
		return nil, invalid("%s", strings.TrimPrefix(err.Error(), sites.ErrInvalidFunnel.Error()+": "))
	}
	for i, st := range def.Steps { // subscription events are commerce, as event_name filters (checkClasses)
		f := Filter{Dimension: "event_name", Op: "eq", Values: []string{st.Value}}
		if st.Type != sites.MatchEventName || !selectsSubscriptions(f) {
			continue
		}
		if slices.Contains(s.DeniedClasses, ClassCommerce) {
			return nil, fmt.Errorf("%w: step %d (event_name %s) is a subscription event, commerce data, which this organization or credential does not allow; use a funnel without it",
				ErrClassDenied, i+1, st.Value)
		}
		check.Filters = append(slices.Clip(check.Filters), f) // for the classes below only
	}
	CostOf(ctx).AddClasses(e.cat.classes(check)...) // the mcp.tool_called entry's classes
	goals, err := e.funnelGoals(ctx, s.OrgID, def.GoalIDs())
	if err != nil {
		return nil, err
	}
	res, err := e.runFunnel(ctx, s.OrgID, s.SiteIDs, q.PerSite, def, goals, q.From, q.To, q.Timezone, q.Filters, q.Breakdown)
	if err != nil || q.Compare == nil {
		return res, err
	}
	prev, err := e.runFunnel(ctx, s.OrgID, s.SiteIDs, q.PerSite, def, goals, q.Compare.From, q.Compare.To, q.Timezone, q.Filters, "")
	if err != nil {
		return nil, err
	}
	res.Previous = &prev.FunnelFigures
	return res, nil
}

func (e *Engine) runFunnel(ctx context.Context, orgID uint32, ids []uint32, perSite bool, def sites.FunnelDefinition, goals []sites.Goal,
	from, to, tz string, filters []Filter, breakdown string) (*FunnelResult, error) {
	cat, err := e.rulesCatalog(ctx, orgID, e.catalogFor(orgID, Query{}), Query{Dimensions: []string{breakdown}, Filters: filters}) // channels.go
	if err != nil {
		return nil, err
	}
	cf, err := cat.compileFunnel(orgID, ids, perSite, def, goals, from, to, tz, filters, breakdown)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, cf.sql, cf.args...)
	if err != nil {
		return nil, fmt.Errorf("funnel query: %w", err)
	}
	defer rows.Close()
	var all funnelRow
	var list []funnelRow
	for rows.Next() {
		var r funnelRow
		dest := []any{&r.total, &r.counts, &r.visitors, &r.medians}
		if cf.breakdown {
			dest = append([]any{&r.d}, dest...)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("funnel scan: %w", err)
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("funnel rows: %w", err)
	}
	switch {
	case !cf.breakdown && len(list) == 1:
		all, list = list[0], nil
	case cf.breakdown && len(list) > 0: // WITH TOTALS arrives after the last data block
		if err := rows.Totals(&all.d, &all.total, &all.counts, &all.visitors, &all.medians); err != nil {
			return nil, fmt.Errorf("funnel totals: %w", err)
		}
	}
	return assembleFunnel(def, from, to, all, list), nil
}

// funnelGoals loads the org's goals when goal steps need them, uncached once if one of ids is unknown (created by
// another process within the cache ttl).
func (e *Engine) funnelGoals(ctx context.Context, orgID uint32, ids []int64) ([]sites.Goal, error) {
	if len(ids) == 0 || e.goals == nil {
		return nil, nil
	}
	goals, err := e.goals.get(ctx, orgID, false)
	if err != nil {
		return nil, fmt.Errorf("load goals: %w", err)
	}
	for _, id := range ids {
		if !slices.ContainsFunc(goals, func(g sites.Goal) bool { return g.ID == id }) {
			if goals, err = e.goals.get(ctx, orgID, true); err != nil {
				return nil, fmt.Errorf("load goals: %w", err)
			}
			break
		}
	}
	return goals, nil
}

// FunnelBatchRun asks for the headline figures of several funnels of one site (the funnel list).
type FunnelBatchRun struct {
	From     string   `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To       string   `json:"to" doc:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string   `json:"timezone,omitempty" doc:"IANA timezone for day boundaries, default the site's."`
	Filters  []Filter `json:"filters,omitempty" doc:"Filters (AND, max 20) as in runFunnel; they select visits."`
	// PerSite as in FunnelRun.
	PerSite bool `json:"-"`
}

// FunnelHeadline is the headline of one funnel of a batch run.
type FunnelHeadline struct {
	Unit       string  `json:"unit" enum:"visits,visitors"`
	Total      uint64  `json:"total" doc:"All tries in the period after filters."`
	Entered    uint64  `json:"entered" doc:"Tries that reached step 1."`
	Completed  uint64  `json:"completed" doc:"Tries that reached the last step."`
	Conversion float64 `json:"conversion" doc:"completed / entered (0-1, 4 decimals)."`
	Error      string  `json:"error,omitempty" doc:"Why this funnel could not be computed (e.g. a step's goal was deleted); its figures are 0."`
}

// FunnelBatchFunc computes headlines (Engine.FunnelBatch); querylimit wraps it.
type FunnelBatchFunc func(ctx context.Context, s Scope, defs []sites.FunnelDefinition, q FunnelBatchRun) ([]FunnelHeadline, error)

// compiledBatch is a batch query: one UNION ALL part per funnel mode; parts[p] lists the defs (indexes) of part p.
type compiledBatch struct {
	sql   string
	args  []any
	parts [][]int
}

// compileFunnelBatch compiles the headline query of defs (validated; invalid ones are left out by the caller via
// skip): per funnel mode one part that reads the period's events once, computes every funnel's step mask per action
// and folds each try once per funnel (untimed), then counts entered and completed tries per funnel.
func (c *Catalog) compileFunnelBatch(orgID uint32, ids []uint32, perSite bool, defs []sites.FunnelDefinition, goals []sites.Goal, skip map[int]bool,
	from, to, tz string, filters []Filter) (*compiledBatch, error) {
	start, end, _, _, err := parsePeriod(from, to, tz, maxRangeDays)
	if err != nil {
		return nil, err
	}
	out := &compiledBatch{}
	var parts []string
	for _, mode := range []string{sites.FunnelSameVisit, sites.FunnelAcrossVisits} {
		var idx []int
		var masks, folds, entered, completed []string
		var maskArgs []any
		for i, d := range defs {
			if skip[i] || d.Mode != mode {
				continue
			}
			gs, gsArgs := eventScope(orgID, ids, start.Add(-24*time.Hour), end.Add(24*time.Hour)) // visit goals
			mask, a, err := funnelMask(ids, d, goals, gs, gsArgs)
			if err != nil {
				return nil, err
			}
			j := len(idx)
			m, l := "m"+strconv.Itoa(j), "l"+strconv.Itoa(j)
			idx = append(idx, i)
			masks = append(masks, mask+" AS "+m)
			maskArgs = append(maskArgs, a...)
			n := len(d.Steps)
			folds = append(folds, funnelFold(n, int64(d.WindowSeconds)*1000, d.StrictOrder, false, funnelArr(m, d.StrictOrder))+".1 AS "+l)
			entered = append(entered, "countIf("+l+" >= 1)")
			completed = append(completed, fmt.Sprintf("countIf(%s >= %d)", l, n))
		}
		if len(idx) == 0 {
			continue
		}
		where, whereArgs, group, having, havingArgs, err := c.funnelTries(orgID, ids, mode, start, end, filters)
		if err != nil {
			return nil, err
		}
		parts = append(parts, "SELECT toUInt8("+strconv.Itoa(len(out.parts))+") AS part, count() AS total, ["+strings.Join(entered, ", ")+
			"] AS entered, ["+strings.Join(completed, ", ")+"] AS completed"+
			" FROM (SELECT "+group+" AS grp, min(ts) AS first, "+strings.Join(folds, ", ")+
			" FROM (SELECT session_id, "+visitorKey(perSite)+" AS vk, ts, event_id, type, "+strings.Join(masks, ", ")+
			" FROM events WHERE "+where+") GROUP BY grp"+having+")")
		out.args = slices.Concat(out.args, maskArgs, whereArgs, havingArgs)
		out.parts = append(out.parts, idx)
	}
	out.sql = strings.Join(parts, " UNION ALL ")
	return out, nil
}

// FunnelBatch computes the headline figures of up to FunnelBatchMax funnels of one site in one query (the funnel
// list). A funnel that cannot be computed (invalid, or a goal step whose goal is gone) gets Error instead of failing
// the batch. Each headline equals the corresponding Funnel run.
func (e *Engine) FunnelBatch(ctx context.Context, s Scope, defs []sites.FunnelDefinition, q FunnelBatchRun) ([]FunnelHeadline, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if len(defs) > FunnelBatchMax {
		return nil, invalid("at most %d funnels per batch", FunnelBatchMax)
	}
	if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters}); err != nil {
		return nil, err
	}
	out := make([]FunnelHeadline, len(defs))
	defs = slices.Clone(defs)
	var ids []int64
	skip := map[int]bool{}
	for i := range defs {
		defs[i].Steps = slices.Clone(defs[i].Steps)
		if err := defs[i].Validate(); err != nil {
			out[i].Error, skip[i] = strings.TrimPrefix(err.Error(), sites.ErrInvalidFunnel.Error()+": "), true
			continue
		}
		ids = append(ids, defs[i].GoalIDs()...)
	}
	goals, err := e.funnelGoals(ctx, s.OrgID, ids)
	if err != nil {
		return nil, err
	}
	for i, d := range defs {
		out[i].Unit = "visits"
		if d.Mode == sites.FunnelAcrossVisits {
			out[i].Unit = "visitors"
		}
		if skip[i] {
			continue
		}
		if _, _, err := funnelMask(s.SiteIDs, d, goals, "", nil); err != nil { // e.g. a deleted goal
			out[i].Error, skip[i] = strings.TrimPrefix(err.Error(), ErrInvalidQuery.Error()+": "), true
		}
	}
	cat, err := e.rulesCatalog(ctx, s.OrgID, e.catalogFor(s.OrgID, Query{}), Query{Filters: q.Filters}) // channels.go
	if err != nil {
		return nil, err
	}
	cb, err := cat.compileFunnelBatch(s.OrgID, s.SiteIDs, q.PerSite, defs, goals, skip, q.From, q.To, q.Timezone, q.Filters)
	if err != nil || len(cb.parts) == 0 {
		return out, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, cb.sql, cb.args...)
	if err != nil {
		return nil, fmt.Errorf("funnel batch query: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var part uint8
		var total uint64
		var entered, completed []uint64
		if err := rows.Scan(&part, &total, &entered, &completed); err != nil {
			return nil, fmt.Errorf("funnel batch scan: %w", err)
		}
		for j, i := range cb.parts[part] {
			h := &out[i]
			h.Total, h.Entered, h.Completed = total, entered[j], completed[j]
			if h.Entered > 0 {
				h.Conversion = math.Round(float64(h.Completed)/float64(h.Entered)*1e4) / 1e4
			}
		}
	}
	return out, rows.Err()
}

// visitorKey is the expression of one person in a funnel: the visitor id, or with perSite the visitor id per website
// or app (a group whose org shares no visitor identity: sites.CrossSiteVisitors).
func visitorKey(perSite bool) string {
	if perSite {
		return "(site_id, visitor_id)"
	}
	return "visitor_id"
}
