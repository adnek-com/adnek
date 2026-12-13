package semantic

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Comparison is a query's result for its comparison period (Query.CompareFrom/CompareTo).
type Comparison struct {
	From   string         `json:"from" doc:"First day of the comparison period."`
	To     string         `json:"to" doc:"Last day of the comparison period."`
	Rows   [][]any        `json:"rows" nullable:"false" doc:"Rows of the comparison period, same columns as the result. Match them by dimension values; with an interval and no dimension by position (bucket 1 with bucket 1): both periods list every bucket, empty ones zero-filled."`
	Totals map[string]any `json:"totals,omitempty" doc:"Metric totals of the comparison period (with totals)."`
	Note   string         `json:"note,omitempty" doc:"Set when the periods differ in length: what the alignment means."`
}

// runCompared runs q for its period and for its comparison period (in the caller's query-limit slot, one after
// the other) and attaches the second result as Comparison.
func (e *Engine) runCompared(ctx context.Context, s Scope, q Query) (*Result, error) {
	if q.CompareFrom == "" || q.CompareTo == "" {
		return nil, invalid("compare_from and compare_to go together")
	}
	days, err := periodDays(q.From, q.To, q.Timezone)
	if err != nil {
		return nil, err
	}
	cdays, err := periodDays(q.CompareFrom, q.CompareTo, q.Timezone)
	if err != nil {
		return nil, invalid("compare_from/compare_to: %s", strings.TrimPrefix(err.Error(), ErrInvalidQuery.Error()+": "))
	}
	cur, prevQ := q, q
	cur.CompareFrom, cur.CompareTo = "", ""
	prevQ.From, prevQ.To, prevQ.CompareFrom, prevQ.CompareTo = q.CompareFrom, q.CompareTo, "", ""
	res, err := e.Run(ctx, s, cur)
	if err != nil {
		return nil, err
	}
	prev, err := e.Run(ctx, s, prevQ)
	if err != nil {
		return nil, err
	}
	res.Comparison = &Comparison{From: q.CompareFrom, To: q.CompareTo, Rows: prev.Rows, Totals: prev.Totals, Note: lengthNote(days, cdays, q.Interval)}
	return res, nil
}

// lengthNote says how periods of different lengths line up ("" when they are equally long).
func lengthNote(days, cdays int, interval string) string {
	if days == cdays {
		return ""
	}
	n := fmt.Sprintf("The comparison period has %d days, the period %d", cdays, days)
	if interval != "" {
		return n + "; rows align by position (first " + interval + " with first " + interval + "), not by date."
	}
	return n + "; totals cover each period as a whole."
}

// periodDays validates a day range and returns its length in days.
func periodDays(from, to, tz string) (int, error) {
	start, end, _, _, err := parsePeriod(from, to, tz, maxRangeDays)
	if err != nil {
		return 0, err
	}
	return int(end.Sub(start).Hours()/24 + 0.5), nil // DST days are 23 or 25 hours
}

// fillBuckets adds the empty time buckets of q's period to an interval result without dimensions sorted by date, so
// the i-th row is always the period's i-th bucket (comparisons align by position, charts get no gaps). Empty buckets
// read 0 for counts and amounts and null for rates and averages (nothing to divide). A result with a row outside the
// period's buckets is left as it is.
func (c *Catalog) fillBuckets(res *Result, q Query) {
	if q.Interval == "" || len(q.Dimensions) > 0 || len(q.Sort) > 0 && q.Sort[0].Field != "date" {
		return
	}
	start, end, loc, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return
	}
	var keys []string
	if q.Interval == "hour" {
		for t := start; t.Before(end); t = t.Add(time.Hour) {
			keys = append(keys, t.In(loc).Format(time.RFC3339))
		}
	} else {
		l := start.In(loc)
		d := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC) // local dates, as ClickHouse returns them
		l = end.Add(-time.Nanosecond).In(loc)
		last := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
		step := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
		switch q.Interval {
		case "week":
			d = d.AddDate(0, 0, -(int(d.Weekday())+6)%7) // Monday
			step = func(t time.Time) time.Time { return t.AddDate(0, 0, 7) }
		case "month":
			d = d.AddDate(0, 0, 1-d.Day())
			step = func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }
		}
		for ; !d.After(last); d = step(d) {
			keys = append(keys, d.Format(dateLayout))
		}
	}
	byKey := make(map[string][]any, len(res.Rows))
	for _, row := range res.Rows {
		k, _ := row[0].(string)
		byKey[k] = row
	}
	for _, k := range keys {
		delete(byKey, k)
	}
	if len(byKey) > 0 { // a row the buckets do not cover: keep the result as it is
		return
	}
	for _, row := range res.Rows {
		byKey[row[0].(string)] = row
	}
	if len(q.Sort) > 0 && q.Sort[0].Desc {
		slices.Reverse(keys)
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	rows := make([][]any, 0, min(len(keys), limit))
	for _, k := range keys[:min(len(keys), limit)] { // the query's limit counts buckets, as it counted rows
		row, ok := byKey[k]
		if !ok {
			row = make([]any, len(res.Columns))
			row[0] = k
			for i, col := range res.Columns[1:] {
				switch m, known := c.metric(col.ID); {
				case !known && strings.HasPrefix(col.ID, goalPrefix) || known && m.Unit == UnitCount: // goal metrics are counts too
					row[i+1] = uint64(0)
				case known && (m.Unit == UnitCurrency || strings.HasPrefix(col.ID, propSumPrefix)): // amounts
					row[i+1] = 0.0
				}

			}
		}
		rows = append(rows, row)
	}
	res.Rows = rows
}
