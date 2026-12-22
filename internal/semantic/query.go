package semantic

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // query timezones must resolve even on hosts/images without zoneinfo

	"github.com/adnek-com/adnek/internal/sites"
)

// ErrInvalidQuery is wrapped by every validation error of Compile/Run.
var ErrInvalidQuery = errors.New("invalid query")

// Filter restricts results to rows where a dimension matches.
type Filter struct {
	Dimension string   `json:"dimension" doc:"Dimension id from the catalog or props.<key>." jsonschema:"Dimension id from the catalog (get_catalog) or props.<key>."`
	Op        string   `json:"op" enum:"eq,neq,contains,not_contains,starts_with,in,not_in" doc:"Comparison operator. in/not_in take 1-100 values, all others exactly one." jsonschema:"One of eq, neq, contains, not_contains, starts_with, in, not_in. in/not_in take 1-100 values, all others exactly one."`
	Values    []string `json:"values" doc:"Values to compare with (case-sensitive)." jsonschema:"Values to compare with (case-sensitive)."`
}

// Sort orders the result by a selected metric, dimension or "date".
type Sort struct {
	Field string `json:"field" doc:"A selected metric or dimension id, or date when an interval is set." jsonschema:"A selected metric or dimension id, or date when an interval is set."`
	Desc  bool   `json:"desc,omitempty" doc:"Sort descending." jsonschema:"Sort descending."`
}

// Query is a semantic query: what to measure, sliced by what, for which sites and period.
type Query struct {
	SiteIDs    []uint32 `json:"site_ids" doc:"The websites, apps or groups to query (site ids, 1-100); all must belong to one organization." jsonschema:"The websites, apps or groups to query (site ids from list_sites, 1-100)."`
	From       string   `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To         string   `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 3660 days." jsonschema:"Last day, YYYY-MM-DD, inclusive. Max range 3660 days."`
	Timezone   string   `json:"timezone,omitempty" doc:"IANA timezone for day boundaries and time buckets, default UTC." jsonschema:"IANA timezone (e.g. Europe/Berlin) for day boundaries and time buckets, default UTC."`
	Metrics    []string `json:"metrics" doc:"Metric ids from the catalog (1-20)." jsonschema:"Metric ids from the catalog (1-20)."`
	Dimensions []string `json:"dimensions,omitempty" doc:"Dimension ids to group by (0-10). Visit-level metrics (bounce_rate, avg_visit_duration) only combine with visit-level dimensions, not page, url, title, host, event_name or props.*." jsonschema:"Dimension ids to group by (0-10). Visit-level metrics (bounce_rate, avg_visit_duration) only combine with visit-level dimensions, not page, url, title, host, event_name or props.*."`
	Interval   string   `json:"interval,omitempty" doc:"Time bucket: hour, day, week or month. Adds a leading date column. Without dimensions every bucket of the period is listed; empty ones read 0 (counts, amounts) or null (rates, averages)." jsonschema:"Optional time bucket: hour, day, week (starting Monday) or month. Adds a leading date column. Without dimensions every bucket of the period is listed (empty ones 0, or null for rates and averages)."`
	Filters    []Filter `json:"filters,omitempty" doc:"Filters, combined with AND (max 20). With visit-level metrics, filters on event-level dimensions select visits that contain a matching action (page/url/title: a matching pageview; neq/not_contains/not_in: visits without one); pageviews, events, outlinks and downloads still count only matching actions." jsonschema:"Filters, combined with AND (max 20). With visit-level metrics, filters on event-level dimensions select visits that contain a matching action (page/url/title: a matching pageview; neq/not_contains/not_in: visits without one); pageviews, events, outlinks and downloads still count only matching actions."`
	Sort       []Sort   `json:"sort,omitempty" doc:"Sort order (max 5). Default: date ascending with an interval, else first metric descending." jsonschema:"Sort order (max 5). Default: date ascending with an interval, else first metric descending."`
	Limit      int      `json:"limit,omitempty" doc:"Max rows, default 100, max 10000." jsonschema:"Max rows, default 100, max 10000."`
	Totals     bool     `json:"totals,omitempty" doc:"Also return the metrics aggregated over all rows (not just the returned page)." jsonschema:"Also return the metrics aggregated over all rows, ignoring limit."`
	// CompareFrom/CompareTo add the same query for a comparison period (Engine.Run, compare.go).
	CompareFrom string `json:"compare_from,omitempty" required:"false" doc:"First day of a comparison period, YYYY-MM-DD (with compare_to): the result adds comparison with the same query over that period." jsonschema:"Optional first day of a comparison period, YYYY-MM-DD (with compare_to), e.g. the previous period or the same days last year; the result adds comparison."`
	// network: built by NetworkQueries; resolves the internal network dimensions (network.go).
	network bool
	// rowFilter: set by Scope.withRowFilter (Engine.Run); shared: the visits Engine.Run found shared with other
	// subjects (sharedVisits), which compile leaves out.
	rowFilter *RowFilter
	shared    []uint64
	CompareTo string `json:"compare_to,omitempty" required:"false" doc:"Last day of the comparison period, inclusive. It may differ in length from the period: interval rows then align by position (day 1 with day 1) and comparison.note says so." jsonschema:"Optional last day of the comparison period, inclusive. A different length is allowed: interval rows align by position and comparison.note says so."`
}

// Column describes one result column.
type Column struct {
	ID   string `json:"id" doc:"date, a dimension id or a metric id."`
	Kind string `json:"kind" enum:"time,dimension,metric"`
	Type string `json:"type" enum:"string,number,datetime"`
}

// Result is a tabular query result; each row has one value per column.
type Result struct {
	Columns []Column `json:"columns" nullable:"false"`
	Rows    [][]any  `json:"rows" nullable:"false"`
	// Totals maps metric id to its value over all rows; set only when the query asked for totals.
	Totals map[string]any `json:"totals,omitempty" doc:"Metric id to value aggregated over all rows (not only the returned page)."`
	// Comparison is the same query over CompareFrom..CompareTo; set only when the query asked for one.
	Comparison *Comparison `json:"comparison,omitempty" doc:"The same query for the comparison period (compare_from/compare_to)."`
}

const (
	maxRangeDays  = 3660
	defaultLimit  = 100
	maxLimit      = 10000
	MaxSites      = 100 // site_ids per query; exported so callers refuse longer lists before authorizing each id
	maxMetrics    = 20
	maxDimensions = 10
	maxFilters    = 20
	maxSorts      = 5
	maxValues     = 100
	maxValueLen   = 1024
	dateLayout    = "2006-01-02"
)

var (
	propKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	tzRe      = regexp.MustCompile(`^[A-Za-z0-9_+\-/]+$`)
)

// intervalExpr maps an interval to its bucket expression; the first %s is the time column,
// the second the quoted timezone literal.
var intervalExpr = map[string]string{
	"hour":  "toStartOfHour(%s, %s)",
	"day":   "toDate(%s, %s)",
	"week":  "toMonday(%s, %s)",
	"month": "toStartOfMonth(%s, %s)",
}

// negated maps negative filter ops to their positive form; in session mode a negative event-level
// filter selects visits without any matching action (countIf(positive) = 0).
var negated = map[string]string{"neq": "eq", "not_contains": "contains", "not_in": "in"}

// compiled is a validated, compiled query.
type compiled struct {
	sql      string
	args     []any
	columns  []Column
	interval string
	loc      *time.Location
	totals   bool // caller wants Result.Totals
	grouped  bool // SQL has GROUP BY ... WITH TOTALS when totals is set; else the single row is the total
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidQuery, fmt.Sprintf(format, a...))
}

// Compile validates q and compiles it to ClickHouse SQL scoped to orgID; goals are the org's goal
// definitions for goal metrics. All user-supplied values are returned as bound args; validation errors
// wrap ErrInvalidQuery.
func (c *Catalog) Compile(orgID uint32, q Query, goals ...sites.Goal) (sql string, args []any, err error) {
	cq, err := c.compile(orgID, q, goals, nil)
	if err != nil {
		return "", nil, err
	}
	return cq.sql, cq.args, nil
}

// compile builds one of two shapes:
//   - event mode: one aggregate over event rows.
//   - session mode (any visit-level metric requested): an inner query aggregates each visit into one row
//     (sessionInner), the outer query derives every requested metric from those rows. A visit belongs to
//     the range by its start. Event-level filters select visits in HAVING (positive ones also restrict the
//     action counters to matching actions, so count metrics equal event mode); event-level dimensions are
//     rejected.
//   - session mode with only visit-level inputs (no event-level filter, no goal metric): the same outer query
//     over visit rows of the visits table (sessionsSource), the dominant cost of the raw shape being its
//     GROUP BY session_id over every action.
//
// Goal metrics are visit counts in both modes: event mode uniqIf(session_id, <goal condition>), session
// mode a per-visit countIf(<goal condition>) column in the inner query, counted where > 0.
func (c *Catalog) compile(orgID uint32, q Query, goals []sites.Goal, calcs []sites.CalculatedMetric) (*compiled, error) {
	if len(q.SiteIDs) == 0 || len(q.SiteIDs) > MaxSites {
		return nil, invalid("site_ids must contain 1-%d sites", MaxSites)
	}
	if len(q.Metrics) == 0 || len(q.Metrics) > maxMetrics {
		return nil, invalid("metrics must contain 1-%d metrics", maxMetrics)
	}
	if len(q.Dimensions) > maxDimensions || len(q.Filters) > maxFilters || len(q.Sort) > maxSorts {
		return nil, invalid("at most %d dimensions, %d filters and %d sort fields", maxDimensions, maxFilters, maxSorts)
	}

	start, end, loc, tz, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}

	limit := q.Limit
	if limit == 0 {
		limit = defaultLimit
	}
	if limit < 0 || limit > maxLimit {
		return nil, invalid("limit must be 1-%d", maxLimit)
	}
	if c.itemsQuery(q) { // product dimensions and item metrics read ecommerce_items (ecommerce.go)
		return c.compileItems(orgID, q, start, end, loc, tz, limit)
	}
	if c.activeQuery(q) { // dau, wau, mau, stickiness: trailing windows over daily states (active.go)
		return c.compileActive(orgID, q, start, end, loc, tz, limit)
	}
	// The events of the range's visits (a day around it): visit filters, visit goals and exits read them.
	visitScope, visitScopeArgs := eventScope(orgID, q.SiteIDs, start.Add(-24*time.Hour), end.Add(24*time.Hour))

	resolve := func(id string) (Metric, error) {
		m, isGoal, err := c.resolveGoalMetric(id, q.SiteIDs, goals, visitScope, visitScopeArgs)
		if err != nil || isGoal {
			return m, err
		}
		if m, ok := c.metric(id); ok {
			if m.activeExpr != "" { // only a calculated metric's operand gets here: compileActive takes the others
				return Metric{}, invalid("metric %q cannot be an operand of a calculated metric", id)
			}
			return m, nil
		}
		return Metric{}, invalid("unknown metric %q", id)
	}
	metrics := make([]Metric, len(q.Metrics))
	sessionMode := false
	for i, id := range q.Metrics {
		cm, isCalc, err := calcByID(id, calcs)
		if err != nil {
			return nil, err
		}
		var m Metric
		if isCalc { // operands resolve like top-level metrics (no nesting: sites.CalculatedMetric.Validate)
			a, err := resolve(cm.MetricA)
			if err != nil {
				return nil, invalid("calculated metric %q: %s", id, strings.TrimPrefix(err.Error(), ErrInvalidQuery.Error()+": "))
			}
			b, err := resolve(cm.MetricB)
			if err != nil {
				return nil, invalid("calculated metric %q: %s", id, strings.TrimPrefix(err.Error(), ErrInvalidQuery.Error()+": "))
			}
			m = Metric{ID: id, Name: cm.Name, Unit: calcUnit(cm.Format), GoodDirection: GoodNeutral,
				calc: &calcSpec{op: cm.Op, format: cm.Format, a: a, b: b}}
		} else if m, err = resolve(id); err != nil {
			return nil, err
		}
		metrics[i] = m
		sessionMode = sessionMode || m.forcesSession()
	}
	for _, id := range q.Dimensions { // per-visit aggregates (exit_page) exist only in session mode
		if d, _, ok := c.dimension(id); ok && d.agg != "" {
			sessionMode = true
		}
	}
	visitNo := false // a visit dimension reads s_visitno (engagement.go)
	for _, id := range append(slices.Clone(q.Dimensions), filterDims(q.Filters)...) {
		if d, _, ok := c.dimension(id); ok && d.visit != "" { // visit dimensions exist only in session mode
			sessionMode, visitNo = true, visitNo || d.history
			// ponytail: the visitor's earlier visits (withVisitNumber) span every subject; under a row filter they would
			// leak whether the visitor visited for other subjects. Compute them from the subject's own events if needed.
			if d.history && q.rowFilter != nil {
				return nil, invalid("%s is not available under a row filter (embed tokens): it counts visits of other subjects", id)
			}
		}
	}
	sessionMode = sessionMode || c.perVisit(q, metrics)

	var (
		sel, group []string
		selArgs    []any
		cols       []Column
		alias      = map[string]string{} // sortable field -> SQL alias
		inDims     []string              // session mode: any(<column>) AS d<i> in the inner query
		visitCols  []string              // session mode: <column> of each dimension, in order
		pageScoped bool                  // event mode: visitors/visits count pageview rows only
		pageDim    bool                  // event mode: grouped by a page-scoped dimension, so the rows are viewed pages
		noPV       bool                  // event mode: the rows read hold no pageviews (withoutPageviews), so nothing is page-scoped
		rowConds   []string              // event mode: action rows the grouped dimensions read (Dimension.rows)
		aggDims    bool                  // session mode: a per-visit aggregate dimension (raw path only)
		timeCol    = "ts"
	)
	if sessionMode {
		timeCol = "s_start"
	}
	if q.Interval != "" {
		f, ok := intervalExpr[q.Interval]
		if !ok {
			return nil, invalid("interval must be one of hour, day, week, month")
		}
		sel = append(sel, fmt.Sprintf(f, timeCol, "'"+tz+"'")+" AS t")
		group = append(group, "t")
		cols = append(cols, Column{ID: "date", Kind: "time", Type: "datetime"})
		alias["date"] = "t"
	}
	for i, id := range q.Dimensions {
		d, a, ok := c.dimension(id)
		if !ok {
			return nil, invalid("unknown dimension %q", id)
		}
		if _, dup := alias[id]; dup {
			return nil, invalid("duplicate dimension %q", id)
		}
		a2 := "d" + strconv.Itoa(i)
		if d.visit != "" { // computed in the outer query from the visit row (engagement.go)
			a2 = "v" + strconv.Itoa(i)
			sel = append(sel, visitExpr(d, tz)+" AS "+a2)
			visitCols = append(visitCols, "0") // keeps sessionsSource's d<i> aliases in dimension order
		} else if sessionMode {
			if !d.session {
				return nil, invalid("dimension %q is per action and cannot be combined with visit-level metrics "+
					"(bounce_rate, avg_visit_duration); use a visit-level dimension such as entry_page or channel", id)
			}
			if d.agg != "" { // computed from the visit's actions: the visits table cannot serve it
				inDims = append(inDims, d.agg+" AS "+a2)
				aggDims = true
			} else {
				inDims = append(inDims, "any("+d.column+") AS "+a2)
			}
			visitCols = append(visitCols, d.column)
			sel = append(sel, a2)
		} else {
			sel = append(sel, d.column+" AS "+a2)
			selArgs = append(selArgs, a...)
		}
		pageScoped = pageScoped || d.page
		pageDim = pageDim || d.page
		if d.rows != "" && !slices.Contains(rowConds, d.rows) {
			rowConds = append(rowConds, d.rows)
		}
		noPV = noPV || withoutPageviews(d.rows)
		group = append(group, a2)
		cols = append(cols, Column{ID: id, Kind: "dimension", Type: "string"})
		alias[id] = a2
	}

	var (
		match     []string // session mode: positive event-level filter conditions
		matchArgs []any
		matchPage bool     // a positive page-scoped filter: visits need a matching pageview
		negTerms  []string // session mode: negative event-level filters as HAVING terms
		negArgs   []any
		visitCond []string // session mode: visit-level filter conditions (also in where)
		visitArgs []any
		outer     []string // session mode: filters on visit dimensions, in the outer query (engagement.go)
		outerArgs []any
	)
	lo, hi := start, end
	if sessionMode {
		// Visits belong to the range by their start (HAVING below), so read their actions around it.
		// ponytail: actions more than a day outside the range are not read, so visits longer than a day are
		// clipped; widen this (or keep a sessions table) if such visits ever matter.
		lo, hi = start.Add(-24*time.Hour), end.Add(24*time.Hour)
	}
	where := []string{"org_id = ?", "site_id IN (" + placeholders(len(q.SiteIDs)) + ")", "ts >= ?", "ts < ?"}
	whereArgs := []any{orgID}
	for _, s := range q.SiteIDs {
		whereArgs = append(whereArgs, s)
	}
	whereArgs = append(whereArgs, lo, hi)
	where = append(where, rowConds...) // trusted catalog SQL, no args
	if f := q.rowFilter; f != nil {    // only actions without the property or of the subject, never a shared visit
		key, err := rowFilterKey(f)
		if err != nil {
			return nil, err
		}
		where, whereArgs = append(where, "props[?] IN ('', ?)"), append(whereArgs, key, f.Value)
		if len(q.shared) > 0 {
			where, whereArgs = append(where, "NOT has(?, session_id)"), append(whereArgs, q.shared)
			visitCond, visitArgs = append(visitCond, "NOT has(?, session_id)"), append(visitArgs, q.shared) // the visits table has no props
		}
	}

	for _, f := range q.Filters {
		d, cond, fargs, err := c.filterSQL(f, visitScope, visitScopeArgs)
		if err != nil {
			return nil, err
		}
		if d.visit != "" {
			outer = append(outer, condition(visitExpr(d, tz), f.Op, len(f.Values)))
			outerArgs = append(outerArgs, stringsToAny(f.Values)...)
			continue
		}
		if sessionMode && !d.session {
			if pos, neg := negated[f.Op]; neg {
				// Every action of a kept visit satisfies the negative filter: the counters need no match.
				negTerms = append(negTerms, "countIf("+condition(d.column, pos, len(f.Values))+") = 0")
				negArgs = append(negArgs, fargs...)
			} else {
				match = append(match, cond)
				matchArgs = append(matchArgs, fargs...)
				matchPage = matchPage || d.page
			}
		} else {
			where = append(where, cond)
			whereArgs = append(whereArgs, fargs...)
			visitCond = append(visitCond, cond)
			visitArgs = append(visitArgs, fargs...)
			if _, neg := negated[f.Op]; !neg && !slices.Contains(f.Values, "") { // rows of other types hold ""
				noPV = noPV || withoutPageviews(d.rows)
			}
		}
		pageScoped = pageScoped || d.page
	}
	pageScoped = pageScoped && !noPV

	counterMatch := "" // session mode: positive event-level filters restrict the action counters
	if len(match) > 0 {
		counterMatch = " AND (" + strings.Join(match, " AND ") + ")"
	}
	var (
		goalCols    []string              // session mode: per-visit goal columns of the inner query
		goalArgs    []any                 // their args, in order
		goalAliases = map[string]string{} // goalSpec.key -> inner column alias
	)
	// exprOf compiles one metric for the mode and appends its args in SQL order (a calculated metric: its operands).
	var exprOf func(m Metric) (string, error)
	exprOf = func(m Metric) (string, error) {
		expr := m.expr
		switch {
		case m.calc != nil:
			a, err := exprOf(m.calc.a)
			if err != nil {
				return "", err
			}
			b, err := exprOf(m.calc.b)
			if err != nil {
				return "", err
			}
			expr = m.calc.sql(a, b)
		case m.goal != nil && sessionMode:
			col, seen := goalAliases[m.goal.key]
			if !seen {
				col = "g" + strconv.Itoa(len(goalCols))
				goalAliases[m.goal.key] = col
				goalCols = append(goalCols, "countIf(("+m.goal.cond+")"+counterMatch+") AS "+col)
				goalArgs = append(append(goalArgs, m.goal.args...), matchArgs...)
			}
			expr = goalSQL(m.goal, "countIf("+col+" > 0)", "count()")
			if m.goal.kind == goalRevenue && m.goal.tracked { // per-visit revenue column next to the goal's
				goalCols = append(goalCols, m.goal.trackedRevenue("("+m.goal.cond+")"+counterMatch)+" AS r"+col)
				goalArgs = append(append(goalArgs, m.goal.args...), matchArgs...)
				expr = "round(sum(r" + col + "), 2)"
			}
		case m.goal != nil && m.goal.kind == goalRevenue && m.goal.tracked:
			// Highest tracked revenue per converting visit, summed (maxMap keys = visits).
			expr = "round(arraySum((maxMapIf([session_id], [if(value > 0, value, " +
				strconv.FormatFloat(m.goal.value, 'f', -1, 64) + ")], " + m.goal.cond + ")).2), 2)"
			selArgs = append(selArgs, m.goal.args...)
		case m.goal != nil:
			visits := "uniqIf(session_id, " + linked + ")"
			if pageScoped {
				visits = "uniqIf(session_id, type = 'pageview')"
			}
			expr = goalSQL(m.goal, "uniqIf(session_id, "+m.goal.cond+")", visits)
			selArgs = append(selArgs, m.goal.args...)
		case sessionMode:
			if m.sessionExpr == "" { // a per-action metric (tracking.go) has no per-visit form
				return "", invalid("metric %q is per action and cannot be combined with visit-level metrics or dimensions", m.ID)
			}
			expr = m.sessionExpr
		case m.exit:
			var a []any
			expr, a = exitSQL(m.ID, visitScope, visitScopeArgs)
			selArgs = append(selArgs, a...)
		case pageScoped && m.pageExpr != "":
			expr = m.pageExpr
		}
		return expr, nil
	}
	for i, m := range metrics {
		if _, dup := alias[m.ID]; dup {
			return nil, invalid("duplicate metric %q", m.ID)
		}
		expr, err := exprOf(m)
		if err != nil {
			return nil, err
		}
		a2 := "m" + strconv.Itoa(i)
		sel = append(sel, expr+" AS "+a2)
		cols = append(cols, Column{ID: m.ID, Kind: "metric", Type: "number"})
		alias[m.ID] = a2
	}

	var order []string
	for _, s := range q.Sort {
		a, ok := alias[s.Field]
		if !ok {
			return nil, invalid("sort field %q must be a selected metric, dimension or date", s.Field)
		}
		dir := " ASC"
		if s.Desc {
			dir = " DESC"
		}
		order = append(order, a+dir)
	}
	if len(order) == 0 {
		if q.Interval != "" {
			order = []string{"t ASC"}
		} else {
			order = []string{"m0 DESC"}
		}
	}

	// No FINAL: it cost 3× at 100M events. A retried INSERT is dropped by ClickHouse
	// (insert_deduplication_token, storage/clickhouse), so duplicates need a queue redelivery after a
	// successful INSERT (worker crash or lost ack before the ack).
	// ponytail: duplicate ceiling = one batch (ADNEK_INGEST_BATCH_SIZE events) per such incident, until a
	// background merge of the ReplacingMergeTree collapses it. uniq metrics (visitors, visits) are exact;
	// counts and sums over-count by those rows, and a duplicated pageview can turn a bounce into a non-bounce.
	// Read with FINAL (or run OPTIMIZE … DEDUPLICATE) for exports that must be exact.
	source := "events WHERE " + strings.Join(where, " AND ")
	args := append(selArgs, whereArgs...)
	switch {
	case sessionMode && !c.raw && !aggDims && len(match) == 0 && len(negTerms) == 0 && len(goalCols) == 0:
		// Every input is visit-level: read the visits table instead of rebuilding visits from events.
		source, args = c.sessionsSource(orgID, q.SiteIDs, start, end, visitCols, visitCond, visitArgs)
	case sessionMode:
		having := []string{"s_start >= ?", "s_start < ?"}
		havingArgs := []any{start, end}
		if len(match) > 0 {
			m := strings.Join(match, " AND ")
			if matchPage { // like event mode's page-scoped visits: a matching pageview
				m = "type = 'pageview' AND " + m
			}
			having = append(having, "countIf("+m+") > 0")
			havingArgs = append(havingArgs, matchArgs...)
		}
		inner := fmt.Sprintf(sessionInner, counterMatch)
		if extra := append(goalCols, inDims...); len(extra) > 0 {
			inner += ", " + strings.Join(extra, ", ")
		}
		// Exceptions that joined no visit (session_id 0) are no visit of their own.
		source = "(" + inner + " FROM " + source + " AND " + linked + " GROUP BY session_id HAVING " + strings.Join(append(having, negTerms...), " AND ") + ")"
		// Bind order: counterMatch in s_pv, s_ev, s_ol, s_dl, s_inst, s_upd, s_exc and s_crash, goal columns, WHERE, HAVING (selArgs is empty
		// in session mode: the outer SELECT only reads inner aliases).
		args = slices.Concat(matchArgs, matchArgs, matchArgs, matchArgs, matchArgs, matchArgs, matchArgs, matchArgs, goalArgs, whereArgs, havingArgs, negArgs)
	}
	if visitNo {
		var hargs []any
		source, hargs = c.withVisitNumber(source, orgID, q.SiteIDs, start, end)
		args = append(args, hargs...)
	}
	if len(outer) > 0 {
		source += " WHERE " + strings.Join(outer, " AND ")
		args = append(args, outerArgs...)
	}

	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM " + source)
	if len(group) > 0 {
		b.WriteString(" GROUP BY " + strings.Join(group, ", "))
		if q.Totals {
			b.WriteString(" WITH TOTALS")
		}
		var having []string
		if metrics[0].ID == "exits" && len(q.Dimensions) > 0 { // an exit pages report lists pages with exits only
			having = append(having, "m0 > 0")
		}
		// A page-scoped breakdown lists viewed pages. Other actions carry page, url and title too (events, engagement
		// pings, errors); without this a page or title only they had showed up as a row with 0 pageviews. Not when the
		// rows read hold no pageviews (noPV: grouped or filtered by exceptions, events and the like).
		if pageDim && !noPV {
			having = append(having, "countIf(type = 'pageview') > 0")
		}
		if len(having) > 0 {
			b.WriteString(" HAVING " + strings.Join(having, " AND "))
		}
	}
	b.WriteString(" ORDER BY " + strings.Join(order, ", ") + " LIMIT " + strconv.Itoa(limit))

	return &compiled{
		sql:      b.String(),
		args:     args,
		columns:  cols,
		interval: q.Interval,
		loc:      loc,
		totals:   q.Totals,
		grouped:  len(group) > 0,
	}, nil
}

// perVisit reports whether every metric, dimension and filter of q has a per-visit form; such a query is counted in
// session mode even without a visit-level metric. Event mode counts the actions in the range, session mode the visits
// starting in it, so a visit across the range's edge would make visitors alone differ from visitors next to
// bounce_rate (Overview KPIs vs a channel breakdown). One mode for both keeps one number per metric, whatever it is
// queried with. Event-level dimensions, per-action metrics and negative event-level filters (which select visits
// without a matching action in session mode) keep event mode.
func (c *Catalog) perVisit(q Query, metrics []Metric) bool {
	for _, m := range metrics {
		if !m.perVisitForm() {
			return false
		}
	}

	for _, id := range q.Dimensions {
		if d, _, ok := c.dimension(id); !ok || !d.session && d.visit == "" {
			return false
		}
	}
	for _, f := range q.Filters {
		d, _, ok := c.dimension(f.Dimension)
		if _, neg := negated[f.Op]; !ok || neg && !d.session && d.visit == "" {
			return false
		}
	}
	return true
}

// sessionsSource returns the session-mode subquery over the visits table (ClickHouse migration 00004) and its
// args: one row per visit with the columns of sessionInner, for visits starting in [start, end). cols are the
// trusted columns of the selected dimensions (aliased d<i>), conds/condArgs the visit-level filters.
//
// The table holds one row per visit and UTC day (rows of one insert block, merged in the background), so:
//   - FINAL merges the rows of a visit's day; partitions (months) never share a key, so it never merges across them.
//   - A visit crosses midnight only if it has an action within visitGap before and after it, so rows that close
//     to a UTC midnight are stitched with GROUP BY session_id (reading a day around the range, like the raw path);
//     all others are complete visits. A GROUP BY over every visit cost as much as the raw path.
//
// Same results as the raw path, except visits longer than a day, which the raw path clips (see compile).
func (c *Catalog) sessionsSource(orgID uint32, siteIDs []uint32, start, end time.Time, cols, conds []string, condArgs []any) (string, []any) {
	gap := int(math.Ceil(c.visitGap.Seconds()))
	edge := fmt.Sprintf("(toUnixTimestamp(start) %% 86400 < %d OR toUnixTimestamp(end) %% 86400 >= %d)", gap, 86400-gap)
	scope := "org_id = ? AND site_id IN (" + placeholders(len(siteIDs)) + ") AND start >= ? AND start < ?"
	filter := ""
	if len(conds) > 0 {
		filter = " AND " + strings.Join(conds, " AND ")
	}
	row, merged := sessionRow, sessionMerge
	for i, col := range cols {
		a := " AS d" + strconv.Itoa(i)
		row += ", " + col + a
		merged += ", any(" + col + ")" + a
	}
	scopeArgs := func(lo, hi time.Time) []any {
		a := []any{orgID}
		for _, s := range siteIDs {
			a = append(a, s)
		}
		return append(a, lo, hi)
	}
	sql := "(" + row + " FROM visits FINAL WHERE " + scope + " AND NOT " + edge + filter +
		" UNION ALL " + merged + " FROM visits FINAL WHERE " + scope + " AND " + edge + filter +
		" GROUP BY session_id HAVING s_start >= ? AND s_start < ?)"
	args := slices.Concat(scopeArgs(start, end), condArgs, scopeArgs(start.Add(-24*time.Hour), end.Add(24*time.Hour)), condArgs, []any{start, end})
	return sql, args
}

// condition returns the SQL condition for op over the trusted expression expr with n placeholders,
// or "" for an unknown op.
func condition(expr, op string, n int) string {
	switch op {
	case "eq":
		return expr + " = ?"
	case "neq":
		return expr + " != ?"
	case "contains":
		return "position(" + expr + ", ?) > 0"
	case "not_contains":
		return "position(" + expr + ", ?) = 0"
	case "starts_with":
		return "startsWith(" + expr + ", ?)"
	case "in":
		return expr + " IN (" + placeholders(n) + ")"
	case "not_in":
		return expr + " NOT IN (" + placeholders(n) + ")"
	}
	return ""
}

// parsePeriod validates a day range and timezone ("" = UTC) and returns its UTC bounds [start, end).
func parsePeriod(fromDay, toDay, tz string, maxDays int) (start, end time.Time, loc *time.Location, zone string, err error) {
	if tz == "" {
		tz = "UTC"
	}
	// The timezone is inlined as a literal (ClickHouse needs a constant), so it must be
	// both a real zone and made of harmless characters only.
	if tz == "Local" || !tzRe.MatchString(tz) {
		return start, end, nil, "", invalid("unknown timezone %q", tz)
	}
	if loc, err = time.LoadLocation(tz); err != nil {
		return start, end, nil, "", invalid("unknown timezone %q", tz)
	}
	from, err := time.Parse(dateLayout, fromDay)
	if err != nil {
		return start, end, nil, "", invalid("from must be YYYY-MM-DD")
	}
	to, err := time.Parse(dateLayout, toDay)
	if err != nil {
		return start, end, nil, "", invalid("to must be YYYY-MM-DD")
	}
	days := int(to.Sub(from).Hours()/24) + 1
	if days < 1 {
		return start, end, nil, "", invalid("to must not be before from")
	}
	if days > maxDays {
		return start, end, nil, "", invalid("range must not exceed %d days", maxDays)
	}
	start = time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc).UTC()
	end = time.Date(to.Year(), to.Month(), to.Day()+1, 0, 0, 0, 0, loc).UTC()
	return start, end, loc, tz, nil
}

// eventScope is the WHERE condition (and its args) of the events of orgID's sites in [lo, hi).
func eventScope(orgID uint32, siteIDs []uint32, lo, hi time.Time) (string, []any) {
	args := []any{orgID}
	for _, s := range siteIDs {
		args = append(args, s)
	}
	return "org_id = ? AND site_id IN (" + placeholders(len(siteIDs)) + ") AND ts >= ? AND ts < ?", append(args, lo, hi)
}

// exitSQL returns the event-mode expression of exits or exit_rate and its args: a pageview row is an exit when it is
// its visit's last pageview among the events of visitScope (eventScope, a day around the range, so visits crossing
// the range edge end where they really end).
// ponytail: the IN set holds one (session_id, ts) per visit of the range; a stored exit flag per pageview (ingest
// cannot know it) or a visits-table column would avoid the scan if exit reports over years time out.
func exitSQL(id, visitScope string, visitScopeArgs []any) (string, []any) {
	exits := "uniqIf(session_id, type = 'pageview' AND (session_id, ts) IN (SELECT session_id, max(ts) FROM events WHERE " +
		visitScope + " AND type = 'pageview' GROUP BY session_id))"
	if id == "exit_rate" {
		return "round(100 * " + exits + " / greatest(uniqIf(session_id, type = 'pageview'), 1), 1)", visitScopeArgs
	}
	return exits, visitScopeArgs
}

// filterSQL validates f and returns its dimension, the SQL condition over the dimension's column and the bound args.
// A filter on a per-visit aggregate (exit_page) selects visits instead: session_id IN the visits of the events in
// visitScope (eventScope, a day around the range) whose aggregate matches; that works in every mode and source.
func (c *Catalog) filterSQL(f Filter, visitScope string, visitScopeArgs []any) (Dimension, string, []any, error) {
	d, a, ok := c.dimension(f.Dimension)
	if !ok {
		return d, "", nil, invalid("unknown filter dimension %q", f.Dimension)
	}
	multi := f.Op == "in" || f.Op == "not_in"
	if f.Dimension == "channel" && (multi || f.Op == "eq" || f.Op == "neq") { // 0.0.x channel ids (network.go)
		vs := slices.Clone(f.Values)
		for i, v := range vs {
			if n, ok := channelAliases[v]; ok {
				vs[i] = n
			}
		}
		f.Values = vs
	}
	if multi && (len(f.Values) == 0 || len(f.Values) > maxValues) {
		return d, "", nil, invalid("filter %q: op %s needs 1-%d values", f.Dimension, f.Op, maxValues)
	}
	if !multi && len(f.Values) != 1 {
		return d, "", nil, invalid("filter %q: op %q needs exactly one value", f.Dimension, f.Op)
	}
	for _, v := range f.Values {
		if len(v) > maxValueLen {
			return d, "", nil, invalid("filter %q: values must be at most %d bytes", f.Dimension, maxValueLen)
		}
	}
	cond := condition(d.column, f.Op, len(f.Values))
	if cond == "" {
		return d, "", nil, invalid("filter %q: unknown op %q", f.Dimension, f.Op)
	}
	args := append(a, stringsToAny(f.Values)...)
	if d.agg != "" {
		cond = "session_id IN (SELECT session_id FROM events WHERE " + visitScope + " GROUP BY session_id HAVING " +
			condition(d.agg, f.Op, len(f.Values)) + ")"
		args = append(slices.Clone(visitScopeArgs), args...)
	}
	return d, cond, args, nil
}

// rowFilterKey is the custom property key of a scope's row filter (Scope.RowFilter: props.srv_<key> or
// visit_props.srv_<key>).
func rowFilterKey(f *RowFilter) (string, error) {
	key, ok := strings.CutPrefix(f.Dimension, propsPrefix)
	if !ok {
		key, ok = strings.CutPrefix(f.Dimension, visitPropsPrefix)
	}
	if !ok || !propKeyRe.MatchString(key) {
		return "", fmt.Errorf("semantic: row filter on %q, which is no custom property", f.Dimension)
	}
	return key, nil
}

func stringsToAny(vs []string) []any {
	out := make([]any, len(vs))
	for i, v := range vs {
		out[i] = v
	}
	return out
}

func placeholders(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

// withoutPageviews reports whether rows (a dimension's trusted row condition) selects action types other than
// pageviews only (exceptions, custom events, outlinks, content blocks, vitals). Grouped by such a dimension, or under a
// positive filter on one, the query reads no pageview: per-page visitors and visits then count the rows read (the
// visitors with that error on the page) instead of pageviews, which would always be 0.
func withoutPageviews(rows string) bool {
	return strings.HasPrefix(rows, "type ") && !strings.Contains(rows, "'pageview'")
}
