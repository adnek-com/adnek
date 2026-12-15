package semantic

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Active users (DAU, WAU, MAU, stickiness): distinct visitors per day and over the trailing 7 and 30 days, for every
// day of the period. The query computes one uniq state per local day of the period and of the 29 days before it,
// merges them over the trailing windows (window functions over at most 3690 rows of states) and averages the
// days of each row; an empty state for every day keeps days without events in the windows and the averages.

// activeLookback is how far the trailing windows reach before a day: the 30-day window covers it and 29 days before.
var activeLookback = map[string]int{"a1": 0, "a7": 6, "a30": 29}

const activeNote = " Active: at least one action (screen, pageview, event, error …) in a visit that day. Cookieless visitor ids " +
	"rotate every day (for apps: every launch), so over 7 and 30 days a returning cookieless visitor counts again; with consent " +
	"(the persisted install or browser id) the windows count each visitor once. Combines only with the other active-user " +
	"metrics, filters and the intervals day, week and month, not with dimensions."

func activeMetrics() []Metric {
	avg := " A row covering several days (week, month, the whole period) shows the average over its days, rounded to 1 decimal."
	return []Metric{
		{
			ID: "dau", Name: "Daily active users", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Distinct visitors active on a day (DAU), averaged over the days of the period.",
			Details:     "Distinct visitor ids with an action on the local day." + avg + activeNote,
			activeExpr:  "round(avg(a1), 1)",
		},
		{
			ID: "wau", Name: "Weekly active users", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Distinct visitors active in the 7 days up to a day (WAU), averaged over the period's days.",
			Details:     "Distinct visitor ids with an action in the trailing 7 local days ending on the day (rolling window, reaching before the period's start)." + avg + activeNote,
			activeExpr:  "round(avg(a7), 1)",
		},
		{
			ID: "mau", Name: "Monthly active users", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Distinct visitors active in the 30 days up to a day (MAU), averaged over the period's days.",
			Details:     "Distinct visitor ids with an action in the trailing 30 local days ending on the day (rolling window, reaching before the period's start)." + avg + activeNote,
			activeExpr:  "round(avg(a30), 1)",
		},
		{
			ID: "stickiness", Name: "Stickiness", Unit: UnitPercent, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "DAU divided by MAU: how many of the month's active visitors come back on a given day.",
			Details: "Sum of the daily active visitors divided by the sum of the monthly active visitors over the days of the row, in " +
				"percent, rounded to 1 decimal (per day: DAU / MAU). null without active visitors. Needs consent: with cookieless " +
				"ids MAU over-counts and stickiness reads too low." + activeNote,
			activeExpr: "round(100 * sum(a1) / sum(a30), 1)",
		},
	}
}

// activeQuery reports whether q asks for an active-user metric (compileActive).
func (c *Catalog) activeQuery(q Query) bool {
	return slices.ContainsFunc(q.Metrics, func(id string) bool { return c.metricByID[id].activeExpr != "" })
}

// compileActive compiles a query of active-user metrics: daily uniq states over the period and the 29 days before it
// (filled with empty states), merged over the trailing windows, then averaged per row.
func (c *Catalog) compileActive(orgID uint32, q Query, start, end time.Time, loc *time.Location, tz string, limit int) (*compiled, error) {
	if len(q.Dimensions) > 0 {
		return nil, invalid("dau, wau, mau and stickiness cannot be broken down by dimensions; filter instead")
	}
	bucket := map[string]string{"": "", "day": "day", "week": "toMonday(day)", "month": "toStartOfMonth(day)"}[q.Interval]
	if _, ok := map[string]bool{"": true, "day": true, "week": true, "month": true}[q.Interval]; !ok {
		return nil, invalid("dau, wau, mau and stickiness take the interval day, week or month")
	}
	var (
		sel      []string
		columns  []Column
		alias    = map[string]string{}
		lookback int
	)
	if bucket != "" {
		sel = append(sel, bucket+" AS t")
		columns = append(columns, Column{ID: "date", Kind: "time", Type: "datetime"})
		alias["date"] = "t"
	}
	for i, id := range q.Metrics {
		m, ok := c.metricByID[id]
		switch {
		case !ok:
			return nil, invalid("unknown metric %q", id)
		case m.activeExpr == "":
			return nil, invalid("metric %q cannot be combined with dau, wau, mau and stickiness; query them separately", id)
		}
		if _, dup := alias[id]; dup {
			return nil, invalid("duplicate metric %q", id)
		}
		for col, n := range activeLookback {
			if strings.Contains(m.activeExpr, col+")") {
				lookback = max(lookback, n)
			}
		}
		a := "m" + strconv.Itoa(i)
		sel = append(sel, m.activeExpr+" AS "+a)
		columns = append(columns, Column{ID: id, Kind: "metric", Type: "number"})
		alias[id] = a
	}

	l := start.In(loc)
	first := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC) // the period's first local day
	lo := time.Date(l.Year(), l.Month(), l.Day()-lookback, 0, 0, 0, 0, loc).UTC()
	days := int(end.Sub(start).Hours()/24+0.5) + lookback // DST days are 23 or 25 hours

	scope, args := eventScope(orgID, q.SiteIDs, lo, end)
	where := []string{scope, linked}
	if f := q.rowFilter; f != nil { // as compile: only actions without the property or of the subject, never a shared visit
		key, err := rowFilterKey(f)
		if err != nil {
			return nil, err
		}
		where, args = append(where, "props[?] IN ('', ?)"), append(args, key, f.Value)
		if len(q.shared) > 0 {
			where, args = append(where, "NOT has(?, session_id)"), append(args, q.shared)
		}
	}
	for _, f := range q.Filters {
		d, _, ok := c.dimension(f.Dimension)
		if ok && (d.visit != "" || d.agg != "" || d.item) {
			return nil, invalid("filter %q is per visit or product; dau, wau, mau and stickiness filter actions only", f.Dimension)
		}
		_, cond, fargs, err := c.filterSQL(f, "", nil)
		if err != nil {
			return nil, err
		}
		where, args = append(where, cond), append(args, fargs...)
	}
	order, err := orderBy(q, alias)
	if err != nil {
		return nil, err
	}

	day := fmt.Sprintf("toDate(ts, '%s')", tz)
	window := func(n int) string {
		return "uniqMerge(s) OVER (ORDER BY d ROWS BETWEEN " + strconv.Itoa(n-1) + " PRECEDING AND CURRENT ROW)"
	}
	daily := "SELECT d AS day, finalizeAggregation(s) AS a1, " + window(7) + " AS a7, " + window(30) + " AS a30 FROM (" +
		"SELECT d, uniqMergeState(s) AS s FROM (" +
		"SELECT " + day + " AS d, uniqState(visitor_id) AS s FROM events WHERE " + strings.Join(where, " AND ") + " GROUP BY d" +
		" UNION ALL SELECT toDate(?) + number AS d, uniqStateIf(toUInt64(0), 0) AS s FROM numbers(?) GROUP BY d" +
		") GROUP BY d)"
	args = append(args, first.AddDate(0, 0, -lookback).Format(dateLayout), days)

	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM (" + daily + ") WHERE day >= toDate(?)")
	args = append(args, first.Format(dateLayout))
	if bucket != "" {
		b.WriteString(" GROUP BY t")
		if q.Totals {
			b.WriteString(" WITH TOTALS")
		}
	}
	b.WriteString(" ORDER BY " + order + " LIMIT " + strconv.Itoa(limit))
	return &compiled{sql: b.String(), args: args, columns: columns, interval: q.Interval, loc: loc, totals: q.Totals, grouped: bucket != ""}, nil
}
