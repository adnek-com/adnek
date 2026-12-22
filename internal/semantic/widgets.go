package semantic

import (
	"slices"

	"github.com/adnek-com/adnek/internal/sites"
)

// WidgetQueries are the queries of one dashboard widget by role; nil when the widget type has none.
type WidgetQueries struct {
	Current, Previous, Series, PreviousSeries *Query
	Goals                                     []sites.Goal // goals widget: the goals queried, in metric order
}

// CompileWidget turns dashboard widget w into its queries for period and the optional comparison period previous;
// base carries the sites, timezone and dashboard filters. goals are the site's goals: a goals widget queries
// conversions and conversion rate of the first w.Limit active ones. Realtime and text widgets have no queries.
func CompileWidget(w sites.Widget, base Query, period sites.Range, previous *sites.Range, goals []sites.Goal) WidgetQueries {
	at := func(rg sites.Range, metrics []string, extra func(*Query)) *Query {
		q := base
		q.SiteIDs, q.Filters = slices.Clone(base.SiteIDs), slices.Clone(base.Filters)
		q.From, q.To, q.Metrics = rg.From, rg.To, metrics
		if extra != nil {
			extra(&q)
		}
		return &q
	}
	var out WidgetQueries
	totals := func(metrics []string) {
		out.Current = at(period, metrics, nil)
		if previous != nil {
			out.Previous = at(*previous, metrics, nil)
		}
	}
	top := func(q *Query, dim string, limit int) {
		q.Dimensions, q.Limit, q.Totals = []string{dim}, limit, true
		q.Sort = []Sort{{Field: w.Metrics[0], Desc: true}}
	}
	switch w.Type {
	case sites.WidgetKPI:
		totals(w.Metrics)
	case sites.WidgetTimeseries:
		series := func(q *Query) { q.Interval = w.Interval }
		out.Current, out.Series = at(period, w.Metrics, nil), at(period, w.Metrics, series)
		if previous != nil {
			out.PreviousSeries = at(*previous, w.Metrics, series)
		}
	case sites.WidgetBreakdown:
		out.Current = at(period, w.Metrics, func(q *Query) { top(q, w.Dimension, w.Limit) })
	case sites.WidgetMap:
		out.Current = at(period, w.Metrics, func(q *Query) {
			if len(w.Geo) == 2 { // a country: its regions
				q.Filters = append(q.Filters, Filter{Dimension: "country", Op: "eq", Values: []string{w.Geo}})
				top(q, "region", 500)
				return
			}
			top(q, "country", 500)
		})
	case sites.WidgetGoals:
		var metrics []string
		for _, g := range goals {
			if g.Archived || len(out.Goals) >= w.Limit {
				continue
			}
			out.Goals = append(out.Goals, g)
			ids := GoalMetricIDs(g.ID)
			metrics = append(metrics, ids[0], ids[1]) // conversions, conversion_rate
		}
		if len(metrics) > 0 {
			totals(metrics)
		}
	}
	return out
}
