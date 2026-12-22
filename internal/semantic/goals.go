package semantic

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// GoalSource loads all goals (archived included) of an org's sites.
type GoalSource interface {
	ListGoalsByOrg(ctx context.Context, orgID uint32) ([]sites.Goal, error)
}

// Goal metric kinds. "conversions" and "conversion_rate" cover all active goals of the queried sites;
// "goal:<id>:<kind>" one goal (archived ones included).
const (
	goalConversions    = "conversions"
	goalConversionRate = "conversion_rate"
	goalRevenue        = "revenue"
	goalPrefix         = "goal:"
)

// GoalMetricIDs lists the per-goal metric ids of goal id.
func GoalMetricIDs(id int64) []string {
	p := goalPrefix + strconv.FormatInt(id, 10) + ":"
	return []string{p + goalConversions, p + goalConversionRate, p + goalRevenue}
}

// goalSpec is a goal metric resolved for one query.
type goalSpec struct {
	kind  string // goalConversions, goalConversionRate or goalRevenue
	key   string // session mode: goal metrics with the same key share one per-visit column
	cond  string // trusted SQL condition matching one converting action; "0" if no goal applies
	args  []any
	value float64 // revenue per conversion
	// tracked: a manual goal's (or a value_mode event goal's) revenue is the value sent with its conversion (the
	// highest in the visit), value where none was sent; once per converting visit like the conversion.
	tracked bool
}

// trackedRevenue is the per-visit revenue of a tracked goal's converting actions (0 where none).
func (g *goalSpec) trackedRevenue(cond string) string {
	return "maxIf(if(value > 0, value, " + strconv.FormatFloat(g.value, 'f', -1, 64) + "), " + cond + ")"
}

// goalCondition returns the condition matching one action of g, so a visit converts where it has a matching action
// and counts once. match_value is bound. Visit goals match the one action where the visit reached the threshold
// (the N-th pageview; the first action at least N seconds after the start), among the visit's events in scope
// (eventScope: a day around the range, as session mode reads visits); scope is not read for other goals.
// ponytail: a visit goal scans and groups the scope's events per visit in an IN subquery (like the raw session
// path); a visits-table form is the upgrade if goal reports over long ranges time out.
func goalCondition(g sites.Goal, scope string, scopeArgs []any) (string, []any) {
	var c string
	switch g.MatchType {
	case sites.MatchPathEquals:
		c = "type = 'pageview' AND path = ?"
	case sites.MatchPathStartsWith:
		c = "type = 'pageview' AND startsWith(path, ?)"
	case sites.MatchPathContains:
		c = "type = 'pageview' AND position(path, ?) > 0"
	case sites.MatchPathMatches: // * = any characters; LIKE metacharacters of the pattern are escaped
		return "(site_id = ? AND type = 'pageview' AND path LIKE ?)", []any{g.SiteID, sites.LikePattern(g.MatchValue)}
	case sites.MatchEventName:
		c, a := propConditions(g.Conditions)
		return "(site_id = ? AND type = 'event' AND name = ?" + c + ")", append([]any{g.SiteID, g.MatchValue}, a...)
	case sites.MatchManual: // the id is a number: safe to inline
		return "(site_id = ? AND type = 'event' AND name = 'goal:" + strconv.FormatInt(g.ID, 10) + "')", []any{g.SiteID}
	case sites.MatchVisitDuration, sites.MatchPagesPerVisit:
		n, err := strconv.Atoi(g.MatchValue) // validated by the store: a whole number, inlined
		if err != nil || n < 1 {
			return "0", nil
		}
		// a: the visit's sorted pageview times (pages) or action times (duration, as s_dur reads every row).
		a, at, reached := "groupArrayIf(ts, type = 'pageview')", "a["+strconv.Itoa(n)+"]", "length(a) >= "+strconv.Itoa(n)
		if g.MatchType == sites.MatchVisitDuration {
			ms := strconv.Itoa(n * 1000)
			a = "groupArray(ts)"
			at = "arrayFirst(t -> toUnixTimestamp64Milli(t) - toUnixTimestamp64Milli(a[1]) >= " + ms + ", a)"
			reached = "toUnixTimestamp64Milli(a[-1]) - toUnixTimestamp64Milli(a[1]) >= " + ms // s_dur >= n
		}
		return "(site_id = ? AND (session_id, ts) IN (SELECT session_id, " + at + " FROM (SELECT session_id, arraySort(" + a +
				") AS a FROM events WHERE " + scope + " AND site_id = ? AND " + linked + " GROUP BY session_id) WHERE " + reached + "))",
			slices.Concat([]any{g.SiteID}, scopeArgs, []any{g.SiteID})
	default: // unknown types never match (the store validates them)
		return "0", nil
	}
	return "(site_id = ? AND " + c + ")", []any{g.SiteID, g.MatchValue}
}

// propConditions returns " AND <condition>" per prop condition (key and value bound, never inlined) and the args.
// The op is checked against the four supported ones; anything else matches nothing (the store validates first).
func propConditions(cs []sites.PropCondition) (string, []any) {
	var b strings.Builder
	var args []any
	for _, c := range cs {
		switch c.Op {
		case sites.CondEq, sites.CondNeq, sites.CondContains, sites.CondStartsWith:
			b.WriteString(" AND " + condition("props[?]", c.Op, 1))
			args = append(args, c.Key, c.Value)
		default:
			b.WriteString(" AND 0")
		}
	}
	return b.String(), args
}

// usesGoals reports whether any metric id needs goal definitions.
func usesGoals(ids []string) bool {
	return slices.ContainsFunc(ids, func(id string) bool {
		return id == goalConversions || id == goalConversionRate || strings.HasPrefix(id, goalPrefix)
	})
}

// parseGoalMetric splits "goal:<id>:<kind>"; ok is false for anything else.
func parseGoalMetric(id string) (goalID int64, kind string, ok bool) {
	rest, found := strings.CutPrefix(id, goalPrefix)
	if !found {
		return 0, "", false
	}
	num, kind, found := strings.Cut(rest, ":")
	n, err := strconv.ParseInt(num, 10, 64)
	if !found || err != nil || n <= 0 || (kind != goalConversions && kind != goalConversionRate && kind != goalRevenue) {
		return 0, "", false
	}
	return n, kind, true
}

// GoalMetricKind returns the catalog metric a per-goal metric id stands for (goal:<id>:conversions is conversions);
// ok is false for any other id.
func GoalMetricKind(id string) (kind string, ok bool) {
	_, kind, ok = parseGoalMetric(id)
	return kind, ok
}

// resolveGoalMetric returns the metric for a goal metric id, using the goals of the queried sites.
// ok is false if id is not a goal metric; err (ErrInvalidQuery) for an unknown or foreign goal. scope: see goalCondition.
func (c *Catalog) resolveGoalMetric(id string, siteIDs []uint32, goals []sites.Goal, scope string, scopeArgs []any) (m Metric, ok bool, err error) {
	inScope := func(g sites.Goal) bool { return slices.Contains(siteIDs, g.SiteID) }
	if base, static := c.metricByID[id]; static && base.goal != nil {
		var conds []string
		var args []any
		for _, g := range goals {
			if !g.Archived && inScope(g) {
				cond, a := goalCondition(g, scope, scopeArgs)
				conds, args = append(conds, cond), append(args, a...)
			}
		}
		cond := "0"
		if len(conds) > 0 {
			cond = strings.Join(conds, " OR ")
		}
		base.goal = &goalSpec{kind: base.goal.kind, key: "any", cond: cond, args: args}
		return base, true, nil
	}
	gid, kind, isGoal := parseGoalMetric(id)
	if !isGoal {
		if strings.HasPrefix(id, goalPrefix) {
			return Metric{}, true, invalid("unknown metric %q: goal metrics are goal:<id>:conversions, goal:<id>:conversion_rate or goal:<id>:revenue", id)
		}
		return Metric{}, false, nil
	}
	i := slices.IndexFunc(goals, func(g sites.Goal) bool { return g.ID == gid && inScope(g) })
	if i < 0 {
		return Metric{}, true, invalid("unknown goal %d for these sites (see list_goals or GET /api/v1/sites/{id}/goals)", gid)
	}
	g := goals[i]
	cond, args := goalCondition(g, scope, scopeArgs)
	spec := &goalSpec{kind: kind, key: strconv.FormatInt(gid, 10), cond: cond, args: args,
		tracked: g.MatchType == sites.MatchManual || g.ValueMode == sites.ValueEvent}

	if g.Value != nil {
		spec.value = *g.Value
	}
	m = Metric{ID: id, Unit: UnitCount, GoodDirection: GoodUp, goal: spec}
	if kind == goalConversionRate {
		m.Unit = UnitPercent
	}
	return m, true, nil
}

// goalSQL returns the metric expression for g over the given converting-visits and visits expressions.
func goalSQL(g *goalSpec, hits, visits string) string {
	switch g.kind {
	case goalConversionRate:
		return "round(100 * " + hits + " / greatest(" + visits + ", 1), 1)"
	case goalRevenue:
		// value comes from a numeric column, never from user text: safe to inline as a literal.
		return "round(toFloat64(" + hits + ") * " + strconv.FormatFloat(g.value, 'f', -1, 64) + ", 2)"
	}
	return hits
}

// orgCache caches each org's definitions (goals, calculated metrics) for ttl.
// ponytail: entries are never evicted (one small slice per org that queried them); add eviction for many orgs.
type orgCache[T any] struct {
	load func(ctx context.Context, orgID uint32) ([]T, error)
	ttl  time.Duration

	mu sync.Mutex
	m  map[uint32]cachedList[T]
}

type cachedList[T any] struct {
	at   time.Time
	list []T
}

func newOrgCache[T any](load func(ctx context.Context, orgID uint32) ([]T, error), ttl time.Duration) *orgCache[T] {
	return &orgCache[T]{load: load, ttl: ttl, m: map[uint32]cachedList[T]{}}
}

func (c *orgCache[T]) get(ctx context.Context, orgID uint32, fresh bool) ([]T, error) {
	c.mu.Lock()
	e, ok := c.m[orgID]
	c.mu.Unlock()
	if ok && !fresh && time.Since(e.at) < c.ttl {
		return e.list, nil
	}
	list, err := c.load(ctx, orgID)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.m[orgID] = cachedList[T]{at: time.Now(), list: list}
	c.mu.Unlock()
	return list, nil
}

func (c *orgCache[T]) forget(orgID uint32) {
	c.mu.Lock()
	delete(c.m, orgID)
	c.mu.Unlock()
}

// UseGoals makes goal metrics resolve against src, cached per org for ttl. Without it "conversions"
// is 0 and every goal:<id> metric is unknown.
func (e *Engine) UseGoals(src GoalSource, ttl time.Duration) {
	e.goals = newOrgCache(src.ListGoalsByOrg, ttl)

}

// ForgetGoals drops the cached goals of an org (call after writing them, so this process sees the change
// at once; other processes see it after the ttl, or at once when a query names a goal they do not know).
func (e *Engine) ForgetGoals(orgID uint32) {
	if e.goals != nil {
		e.goals.forget(orgID)
	}
}

// goalsFor loads the goals q needs: none if it uses no goal metric; reloaded uncached once if it names
// a goal id the cache does not know (created by another process within the ttl).
func (e *Engine) goalsFor(ctx context.Context, orgID uint32, q Query) ([]sites.Goal, error) {
	if e.goals == nil || !usesGoals(q.Metrics) {
		return nil, nil
	}
	goals, err := e.goals.get(ctx, orgID, false)
	if err != nil {
		return nil, err
	}
	for _, id := range q.Metrics {
		if gid, _, ok := parseGoalMetric(id); ok && !slices.ContainsFunc(goals, func(g sites.Goal) bool { return g.ID == gid }) {
			return e.goals.get(ctx, orgID, true)
		}
	}
	return goals, nil
}
