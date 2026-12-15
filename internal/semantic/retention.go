package semantic

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Retention cohorts: people grouped by the period of their first entry action (first visit, a goal or a custom
// event), and per later period the share of them that came back (any visit, a goal or a custom event). A person is a
// consented visitor id or a user id: cookieless visitor ids rotate daily, so they never return in a later period and
// are left out. Aggregates only: no id leaves the query.

// Retention granularities, people and conditions.
const (
	RetentionDay   = "day"
	RetentionWeek  = "week"
	RetentionMonth = "month"

	RetentionByVisitor = "visitor"
	RetentionByUser    = "user"

	RetentionFirstVisit = "first_visit"
	RetentionAnyVisit   = "any_visit"
	RetentionGoal       = sites.StepGoal       // goal_id
	RetentionEvent      = sites.MatchEventName // event_name
)

// retentionLimits are per granularity: the default and largest number of periods after the cohort period, and the
// longest entry range in days (the cohort rows).
var retentionLimits = map[string]struct{ periods, maxPeriods, maxDays int }{
	RetentionDay:   {14, 31, 92},
	RetentionWeek:  {8, 26, 371},
	RetentionMonth: {6, 18, 731},
}

// RetentionCondition is the entry or return action of a retention query.
type RetentionCondition struct {
	Type  string `json:"type" enum:"first_visit,any_visit,goal_id,event_name" doc:"Entry: first_visit (the person's first visit within a year before), goal_id or event_name. Return: any_visit, goal_id or event_name." jsonschema:"Entry: first_visit, goal_id or event_name. Return: any_visit, goal_id or event_name."`
	Value string `json:"value,omitempty" maxLength:"512" doc:"goal_id: the goal id; event_name: the custom event name (case-sensitive). Empty for first_visit and any_visit." jsonschema:"goal_id: the goal id (list_goals); event_name: the custom event name, case-sensitive. Empty for first_visit and any_visit."`
}

// RetentionQuery asks for a cohort table.
type RetentionQuery struct {
	From        string             `json:"from" doc:"First day of the entry range, YYYY-MM-DD; widened to the start of its period." jsonschema:"First day of the entry range, YYYY-MM-DD (widened to the start of its period)."`
	To          string             `json:"to" doc:"Last day of the entry range, YYYY-MM-DD; widened to the end of its period. Max 92 days (day), 371 (week), 731 (month)." jsonschema:"Last day of the entry range, YYYY-MM-DD (widened to the end of its period). Max 92 days for day, 371 for week, 731 for month."`
	Timezone    string             `json:"timezone,omitempty" doc:"IANA time zone of the period boundaries; default the site's." jsonschema:"IANA time zone of the period boundaries, default the site's."`
	Granularity string             `json:"granularity,omitempty" enum:"day,week,month" doc:"Length of a period; default week (weeks start on Monday)." jsonschema:"day, week (default, Monday to Sunday) or month."`
	Periods     int                `json:"periods,omitempty" minimum:"0" maximum:"31" doc:"Periods after the cohort period to report; default 14 days, 8 weeks or 6 months; max 31, 26 or 18." jsonschema:"Periods after the cohort period, default 14 days / 8 weeks / 6 months, max 31 / 26 / 18."`
	By          string             `json:"by,omitempty" enum:"visitor,user" doc:"Who is a person: visitor (consented visitor ids; default) or user (user ids sent with setUserId)." jsonschema:"visitor (consented visitor ids, default) or user (user ids)."`
	Entry       RetentionCondition `json:"entry,omitzero" doc:"What puts a person into a cohort; default first_visit." jsonschema:"Entry action, default {type: first_visit}."`
	Return      RetentionCondition `json:"return,omitzero" doc:"What counts as coming back; default any_visit." jsonschema:"Return action, default {type: any_visit}."`
	Filters     []Filter           `json:"filters,omitempty" doc:"Filters (AND, max 20). They select visits: only actions of matching visits count, for entry and return." jsonschema:"Filters (AND, max 20) as in query; they select visits for entry and return actions."`
	// PerSite counts each member's people apart on a group (set by the caller when the organization does not share
	// the identity of this kind of person across its websites and apps): a person is (site_id, id).
	PerSite bool `json:"-"`
}

// RetentionCell is the people of a cohort who came back in one period.
type RetentionCell struct {
	Period   int     `json:"period" doc:"N: the N-th period after the cohort period."`
	Returned uint64  `json:"returned" doc:"People of the cohort with a return action in this period."`
	Rate     float64 `json:"rate" doc:"returned / cohort size (0-1, 4 decimals)."`
	Running  bool    `json:"running,omitempty" doc:"The period has not ended yet, so the figure can still grow."`
}

// RetentionCohort is one row of the cohort table.
type RetentionCohort struct {
	Period string          `json:"period" doc:"Start of the cohort period, YYYY-MM-DD."`
	Size   uint64          `json:"size" doc:"People whose first entry action in the range fell in this period."`
	Cells  []RetentionCell `json:"cells" nullable:"false" doc:"Periods 1..N that have started; recent cohorts have fewer."`
}

// RetentionResult is a cohort table.
type RetentionResult struct {
	Granularity string            `json:"granularity" enum:"day,week,month"`
	By          string            `json:"by" enum:"visitor,user"`
	From        string            `json:"from" doc:"Start of the first cohort period (from widened)."`
	To          string            `json:"to" doc:"Last day of the last cohort period (to widened)."`
	Periods     int               `json:"periods"`
	People      uint64            `json:"people" doc:"People in all cohorts."`
	Cohorts     []RetentionCohort `json:"cohorts" nullable:"false" doc:"Cohort periods with at least one person, oldest first."`
	Average     []RetentionCell   `json:"average" nullable:"false" doc:"Per period: returned and rate over the cohorts whose period has ended (weighted by size)."`
	// CookielessVisitors is set only when no cohort qualifies with by = visitor.
	CookielessVisitors *uint64 `json:"cookieless_visitors,omitempty" doc:"Only when no cohort qualifies (by = visitor): visitors without consent in the range. Their ids rotate daily, so they cannot be followed across periods."`
}

// RetentionFunc computes a cohort table (Engine.Retention); querylimit wraps it.
type RetentionFunc func(ctx context.Context, s Scope, q RetentionQuery) (*RetentionResult, error)

// civil date helpers: a civil date is a UTC midnight.
func periodFloor(d time.Time, g string) time.Time {
	switch g {
	case RetentionWeek:
		return d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	case RetentionMonth:
		return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return d
}

func addPeriods(d time.Time, g string, n int) time.Time {
	switch g {
	case RetentionWeek:
		return d.AddDate(0, 0, 7*n)
	case RetentionMonth:
		return d.AddDate(0, n, 0)
	}
	return d.AddDate(0, 0, n)
}

// periodDiff is the trusted SQL of the number of periods from Date c to Date d (both period starts).
var periodDiff = map[string]string{
	RetentionDay:   "dateDiff('day', c, d)",
	RetentionWeek:  "intDiv(dateDiff('day', c, d), 7)",
	RetentionMonth: "dateDiff('month', c, d)",
}

// normalize fills defaults and validates q (errors wrap ErrInvalidQuery).
func (q *RetentionQuery) normalize() error {
	if q.Granularity == "" {
		q.Granularity = RetentionWeek
	}
	lim, ok := retentionLimits[q.Granularity]
	if !ok {
		return invalid("granularity must be day, week or month")
	}
	if q.Periods == 0 {
		q.Periods = lim.periods
	}
	if q.Periods < 1 || q.Periods > lim.maxPeriods {
		return invalid("periods must be 1-%d for %s", lim.maxPeriods, q.Granularity)
	}
	if q.By == "" {
		q.By = RetentionByVisitor
	}
	if q.By != RetentionByVisitor && q.By != RetentionByUser {
		return invalid("by must be visitor or user")
	}
	if q.Entry.Type == "" {
		q.Entry.Type = RetentionFirstVisit
	}
	if q.Return.Type == "" {
		q.Return.Type = RetentionAnyVisit
	}
	for _, c := range []struct {
		name, all string
		c         RetentionCondition
	}{{"entry", RetentionFirstVisit, q.Entry}, {"return", RetentionAnyVisit, q.Return}} {
		switch c.c.Type {
		case c.all:
		case RetentionGoal:
			if _, err := strconv.ParseInt(c.c.Value, 10, 64); err != nil {
				return invalid("%s: value must be a goal id (see list_goals)", c.name)
			}
		case RetentionEvent:
			if c.c.Value == "" || len(c.c.Value) > sites.MaxGoalMatchValue {
				return invalid("%s: value must be an event name (1-%d characters)", c.name, sites.MaxGoalMatchValue)
			}
		default:
			return invalid("%s: type must be %s, goal_id or event_name", c.name, c.all)
		}
	}
	return nil
}

// condition is the trusted SQL of one action matching c (bound args): "1" for first_visit and any_visit.
func (c RetentionCondition) condition(ids []uint32, goals []sites.Goal, scope string, scopeArgs []any) (string, []any, error) {
	if c.Type == RetentionFirstVisit || c.Type == RetentionAnyVisit {
		return "1", nil, nil
	}
	return stepCondition(ids, 0, sites.FunnelStep{Type: c.Type, Value: c.Value}, goals, scope, scopeArgs)
}

// retentionWindow is the civil and absolute bounds of a normalized query: the cohort periods [fromC, toC) and the
// events read [lo, hi).
type retentionWindow struct {
	fromC, toC         time.Time // civil
	start, end, lo, hi time.Time
	loc                *time.Location
	zone               string
}

func retentionBounds(q RetentionQuery) (retentionWindow, error) {
	var w retentionWindow
	_, _, loc, zone, err := parsePeriod(q.From, q.To, q.Timezone, retentionLimits[q.Granularity].maxDays)
	if err != nil {
		return w, err
	}
	from, _ := time.Parse(dateLayout, q.From) // parsePeriod validated both
	to, _ := time.Parse(dateLayout, q.To)
	local := func(d time.Time) time.Time { return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc).UTC() }
	w.fromC, w.toC = periodFloor(from, q.Granularity), addPeriods(periodFloor(to, q.Granularity), q.Granularity, 1)
	w.start, w.end = local(w.fromC), local(w.toC)
	w.lo, w.hi = w.start, local(addPeriods(w.toC, q.Granularity, q.Periods))
	if q.Entry.Type == RetentionFirstVisit { // a first visit has no earlier visit within the history lookback
		w.lo = w.start.Add(-historyLookback)
	}
	w.loc, w.zone = loc, zone
	return w, nil
}

// compileRetention compiles a normalized query over the sites ids.
//
// Shape: the inner query folds each person's actions into the time of their first entry action and the distinct
// periods of their return actions; the middle query turns those into period numbers relative to the cohort period;
// the outer query counts people per cohort and, per period 1..N, those whose numbers contain it (sumForEach).
//
// ponytail: computed per request from raw events, one GROUP BY per person; first_visit reads a year of the persons'
// events before the range (like visitor_type). A first-seen table written by ingest is the upgrade if that times out.
func (c *Catalog) compileRetention(orgID uint32, ids []uint32, q RetentionQuery, w retentionWindow, goals []sites.Goal) (string, []any, error) {
	wide, wideArgs := eventScope(orgID, ids, w.lo.Add(-24*time.Hour), w.hi.Add(24*time.Hour)) // visit goals, filters
	entry, entryArgs, err := q.Entry.condition(ids, goals, wide, wideArgs)
	if err != nil {
		return "", nil, invalid("entry: %s", trimInvalid(err))
	}
	ret, retArgs, err := q.Return.condition(ids, goals, wide, wideArgs)
	if err != nil {
		return "", nil, invalid("return: %s", trimInvalid(err))
	}
	fw, fargs, err := c.visitFilters(q.Filters, wide, wideArgs)
	if err != nil {
		return "", nil, err
	}
	scope, scopeArgs := eventScope(orgID, ids, w.lo, w.hi)
	scope += " AND " + linked // a visitless exception is no return
	key, who := "visitor_id", "consent > 0"
	if q.By == RetentionByUser {
		key, who = "user_id", "user_id != ''"
	}
	if q.PerSite {
		key = "(site_id, " + key + ")"
	}
	tz := "'" + w.zone + "'" // validated by parsePeriod
	period := func(col string) string { return fmt.Sprintf(intervalExpr[q.Granularity], col, tz) }
	where := scope + " AND " + who
	for _, f := range fw {
		where += " AND " + f
	}
	sql := "SELECT c, count() AS size, sumForEach(arrayMap(n -> toUInt64(has(idx, n)), range(1, " + strconv.Itoa(q.Periods+1) + "))) AS ret" +
		" FROM (SELECT " + period("first") + " AS c, arrayMap(d -> " + periodDiff[q.Granularity] + ", r) AS idx" +
		" FROM (SELECT " + key + " AS pk, minIf(ts, " + entry + ") AS first, groupUniqArrayIf(" + period("ts") + ", (" + ret + ") AND ts >= ?) AS r" +
		" FROM events WHERE " + where + " GROUP BY pk HAVING first >= ? AND first < ?))" +
		" GROUP BY c ORDER BY c"
	args := slices.Concat(entryArgs, retArgs, []any{w.start}, scopeArgs, fargs, []any{w.start, w.end})
	return sql, args, nil
}

// trimInvalid drops the ErrInvalidQuery prefix of a nested validation error.
func trimInvalid(err error) string {
	s := err.Error()
	if p := ErrInvalidQuery.Error() + ": "; len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}

// retentionRow is one scanned cohort row.
type retentionRow struct {
	cohort time.Time // civil
	size   uint64
	ret    []uint64 // periods 1..N
}

// assembleRetention builds the result: cells only for periods that have started by today (civil, in the query's
// zone), the current one marked running; the average over ended periods only.
func assembleRetention(q RetentionQuery, w retentionWindow, rows []retentionRow, today time.Time) *RetentionResult {
	res := &RetentionResult{Granularity: q.Granularity, By: q.By, Periods: q.Periods, Cohorts: []RetentionCohort{}, Average: []RetentionCell{},
		From: w.fromC.Format(dateLayout), To: w.toC.AddDate(0, 0, -1).Format(dateLayout)}
	rate := func(a, b uint64) float64 {
		if b == 0 {
			return 0
		}
		return math.Round(float64(a)/float64(b)*1e4) / 1e4
	}
	current := periodFloor(today, q.Granularity)
	sumRet, sumSize := make([]uint64, q.Periods), make([]uint64, q.Periods)
	for _, r := range rows {
		res.People += r.size
		co := RetentionCohort{Period: r.cohort.Format(dateLayout), Size: r.size, Cells: []RetentionCell{}}
		for n := 1; n <= q.Periods; n++ {
			p := addPeriods(r.cohort, q.Granularity, n)
			if p.After(current) {
				break
			}
			var got uint64
			if n-1 < len(r.ret) {
				got = r.ret[n-1]
			}
			running := p.Equal(current)
			co.Cells = append(co.Cells, RetentionCell{Period: n, Returned: got, Rate: rate(got, r.size), Running: running})
			if !running {
				sumRet[n-1] += got
				sumSize[n-1] += r.size
			}
		}
		res.Cohorts = append(res.Cohorts, co)
	}
	for n := range q.Periods {
		if sumSize[n] == 0 {
			break
		}
		res.Average = append(res.Average, RetentionCell{Period: n + 1, Returned: sumRet[n], Rate: rate(sumRet[n], sumSize[n])})
	}
	return res
}

// Retention computes a cohort table over the sites of the authorized scope s (one website or app, or a group's
// members). Filters may not use visitor-level dimensions without s.VisitorLevel. Invalid queries wrap ErrInvalidQuery.
func (e *Engine) Retention(ctx context.Context, s Scope, q RetentionQuery) (*RetentionResult, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters}); err != nil {
		return nil, err
	}
	if len(s.SiteIDs) == 0 {
		return nil, invalid("site_ids is required")
	}
	if err := q.normalize(); err != nil {
		return nil, err
	}
	w, err := retentionBounds(q)
	if err != nil {
		return nil, err
	}
	// The follow-up periods are shown too, so they count towards the scope's longest period; the first_visit history
	// before the range only decides who is new and does not.
	if days := int(math.Round(w.hi.Sub(w.start).Hours() / 24)); s.MaxRangeDays > 0 && days > s.MaxRangeDays {
		return nil, invalid("the cohorts with their %d follow-up periods cover %d days; this connection may query at most %d days "+
			"at a time: use fewer periods, a shorter range or a finer granularity", q.Periods, days, s.MaxRangeDays)
	}
	var goalIDs []int64
	classes := Query{Filters: slices.Clip(q.Filters)} // the filters and the event conditions, for the mcp.tool_called entry
	for _, c := range []RetentionCondition{q.Entry, q.Return} {
		if c.Type == RetentionEvent { // subscription events are commerce, as event_name filters (checkClasses)
			f := Filter{Dimension: "event_name", Op: "eq", Values: []string{c.Value}}
			if err := e.cat.checkClasses(s, Query{Filters: []Filter{f}}); err != nil {
				return nil, err
			}
			classes.Filters = append(classes.Filters, f)
		}
		if c.Type == RetentionGoal {
			id, _ := strconv.ParseInt(c.Value, 10, 64)
			goalIDs = append(goalIDs, id)
		}
	}
	CostOf(ctx).AddClasses(e.cat.classes(classes)...)
	goals, err := e.funnelGoals(ctx, s.OrgID, goalIDs)
	if err != nil {
		return nil, err
	}
	cat, err := e.rulesCatalog(ctx, s.OrgID, e.catalogFor(s.OrgID, Query{}), Query{Filters: q.Filters}) // channels.go
	if err != nil {
		return nil, err
	}
	sql, args, err := cat.compileRetention(s.OrgID, s.SiteIDs, q, w, goals)
	if err != nil {
		return nil, err
	}
	qctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(qctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("retention query: %w", err)
	}
	var list []retentionRow
	for rows.Next() {
		var r retentionRow
		if err := rows.Scan(&r.cohort, &r.size, &r.ret); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("retention scan: %w", err)
		}
		r.cohort = time.Date(r.cohort.Year(), r.cohort.Month(), r.cohort.Day(), 0, 0, 0, 0, time.UTC)
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("retention rows: %w", err)
	}
	_ = rows.Close()
	now := time.Now().In(w.loc)
	res := assembleRetention(q, w, list, time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
	if res.People == 0 && q.By == RetentionByVisitor { // explain an empty table: how many could not be followed
		scope, scopeArgs := eventScope(s.OrgID, s.SiteIDs, w.start, w.end)
		var n uint64
		if err := e.conn.QueryRow(qctx, "SELECT uniq(visitor_id) FROM events WHERE "+scope+" AND consent = 0", scopeArgs...).Scan(&n); err != nil {
			return nil, fmt.Errorf("retention cookieless: %w", err)
		}
		res.CookielessVisitors = &n
	}
	return res, nil
}
