package semantic

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// Insights ("movers & shakers"): a period against a comparison period, and per dimension
// the values whose metric changed most, absolutely and relatively. Everything is two semantic queries per dimension
// (plus the totals), run through the caller's runner, so the per-org query limit and the scope apply.

// RunFunc runs one semantic query (Engine.Run behind the per-org query limit).
type RunFunc func(ctx context.Context, s Scope, q Query) (*Result, error)

// DefaultInsightDimensions are the dimensions compared when a request names none.
var DefaultInsightDimensions = []string{"channel", "referrer_host", "utm_campaign", "entry_page", "page", "country", "device_type", "browser"}

const (
	maxInsightDimensions = 10
	insightRows          = 1000 // values read per dimension and period
	defaultMovers        = 5
	maxMovers            = 20
)

// InsightsQuery asks for the movers of one additive metric between two periods.
type InsightsQuery struct {
	SiteIDs     []uint32 `json:"-"`
	From        string   `json:"from" doc:"First day of the period, YYYY-MM-DD." jsonschema:"First day of the period, YYYY-MM-DD."`
	To          string   `json:"to" doc:"Last day of the period, YYYY-MM-DD." jsonschema:"Last day of the period, YYYY-MM-DD."`
	CompareFrom string   `json:"compare_from,omitempty" doc:"First day of the comparison period; default: the same number of days right before from." jsonschema:"First day of the comparison period; default: the same number of days right before from."`
	CompareTo   string   `json:"compare_to,omitempty" doc:"Last day of the comparison period." jsonschema:"Last day of the comparison period (with compare_from)."`
	Timezone    string   `json:"timezone,omitempty" doc:"IANA timezone, default UTC (use the site's)." jsonschema:"IANA timezone, default UTC; use the site's timezone."`
	Metric      string   `json:"metric,omitempty" doc:"A count or currency metric, default visitors (also goal:<id>:conversions)." jsonschema:"A count or currency metric id, default visitors (e.g. visits, pageviews, conversions, revenue, goal:<id>:conversions)."`
	Dimensions  []string `json:"dimensions,omitempty" maxItems:"10" doc:"Dimensions to compare (default channel, referrer_host, utm_campaign, entry_page, page, country, device_type, browser)." jsonschema:"Dimension ids to compare (max 10); default channel, referrer_host, utm_campaign, entry_page, page, country, device_type, browser."`
	Filters     []Filter `json:"filters,omitempty" maxItems:"20" doc:"Filters for both periods (AND)." jsonschema:"Optional filters for both periods (AND), as in query."`
	MinVolume   float64  `json:"min_volume,omitempty" minimum:"0" doc:"A value counts only if its metric reaches this in either period; default 1% of the larger period total, at least 10." jsonschema:"A value counts only if its metric reaches this in either period (noise floor); default 1% of the larger period total, at least 10."`
	Limit       int      `json:"limit,omitempty" minimum:"0" maximum:"20" doc:"Movers per list and dimension, default 5." jsonschema:"Movers per list and dimension, default 5, max 20."`
}

// Mover is one dimension value and its change.
type Mover struct {
	Value        string   `json:"value"`
	Current      float64  `json:"current"`
	Previous     float64  `json:"previous"`
	Change       float64  `json:"change" doc:"current - previous."`
	ChangePct    *float64 `json:"change_pct" doc:"Change in percent of previous; null when previous is 0 (a new value)."`
	Contribution *float64 `json:"contribution" doc:"Change in percent of the total change of the metric; null when the total did not change."`
}

// DimensionMovers are the movers of one dimension.
type DimensionMovers struct {
	Dimension string  `json:"dimension"`
	Risers    []Mover `json:"risers" nullable:"false" doc:"Biggest absolute increases, largest first."`
	Fallers   []Mover `json:"fallers" nullable:"false" doc:"Biggest absolute decreases, largest first."`
	Relative  []Mover `json:"relative" nullable:"false" doc:"Biggest relative changes either way (values above the volume floor in both periods)."`
}

// Insights is the result of RunInsights.
type Insights struct {
	Metric      string            `json:"metric"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	CompareFrom string            `json:"compare_from"`
	CompareTo   string            `json:"compare_to"`
	Current     float64           `json:"current" doc:"Metric total of the period."`
	Previous    float64           `json:"previous" doc:"Metric total of the comparison period."`
	ChangePct   *float64          `json:"change_pct" doc:"null when previous is 0."`
	MinVolume   float64           `json:"min_volume" doc:"The volume floor applied."`
	Dimensions  []DimensionMovers `json:"dimensions" nullable:"false"`
}

// RunInsights validates q and computes its movers with run within scope s.
func (c *Catalog) RunInsights(ctx context.Context, run RunFunc, s Scope, q InsightsQuery) (*Insights, error) {
	if q.Metric == "" {
		q.Metric = "visitors"
	}
	if m, ok := c.metricByID[q.Metric]; ok {
		if m.Unit != UnitCount && m.Unit != UnitCurrency {
			return nil, invalid("metric %q is a %s; insights compare additive metrics (counts or amounts)", q.Metric, m.Unit)
		}
	} else if !strings.HasPrefix(q.Metric, "goal:") || strings.HasSuffix(q.Metric, ":conversion_rate") {
		return nil, invalid("unknown or non-additive metric %q", q.Metric)
	}
	if len(q.Dimensions) == 0 {
		q.Dimensions = DefaultInsightDimensions
	}
	if len(q.Dimensions) > maxInsightDimensions {
		return nil, invalid("at most %d dimensions", maxInsightDimensions)
	}
	if q.Limit == 0 {
		q.Limit = defaultMovers
	}
	if q.Limit < 0 || q.Limit > maxMovers {
		return nil, invalid("limit must be 1-%d", maxMovers)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	if q.CompareFrom == "" && q.CompareTo == "" {
		days := int(math.Round(end.Sub(start).Hours() / 24))
		from, _ := time.Parse(dateLayout, q.From)
		q.CompareFrom, q.CompareTo = from.AddDate(0, 0, -days).Format(dateLayout), from.AddDate(0, 0, -1).Format(dateLayout)
	}
	if _, _, _, _, err := parsePeriod(q.CompareFrom, q.CompareTo, q.Timezone, maxRangeDays); err != nil {
		return nil, err
	}

	base := Query{SiteIDs: q.SiteIDs, Timezone: q.Timezone, Metrics: []string{q.Metric}, Filters: q.Filters}
	period := func(cur bool, dim string) Query {
		x := base
		x.From, x.To = q.From, q.To
		if !cur {
			x.From, x.To = q.CompareFrom, q.CompareTo
		}
		if dim != "" {
			x.Dimensions, x.Limit = []string{dim}, insightRows
		}
		return x
	}
	results := make([][2]*Result, len(q.Dimensions)+1) // [0]: totals
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(3) // the per-org limit admits a few at once; more would only queue
	for i := range results {
		dim := ""
		if i > 0 {
			dim = q.Dimensions[i-1]
		}
		for j, cur := range []bool{true, false} {
			g.Go(func() (err error) {
				results[i][j], err = run(gctx, s, period(cur, dim))
				return err
			})
		}
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	total := func(r *Result) float64 {
		if len(r.Rows) == 0 {
			return 0
		}
		return toFloat(r.Rows[0][len(r.Rows[0])-1])
	}
	out := &Insights{Metric: q.Metric, From: q.From, To: q.To, CompareFrom: q.CompareFrom, CompareTo: q.CompareTo,
		Current: total(results[0][0]), Previous: total(results[0][1]), Dimensions: []DimensionMovers{}}
	out.ChangePct = pct(out.Current-out.Previous, out.Previous)
	out.MinVolume = q.MinVolume
	if out.MinVolume == 0 {
		out.MinVolume = math.Max(10, math.Round(math.Max(out.Current, out.Previous)/100))
	}
	totalChange := out.Current - out.Previous
	for i, dim := range q.Dimensions {
		movers := moversOf(results[i+1][0], results[i+1][1], out.MinVolume, totalChange)
		dm := DimensionMovers{Dimension: dim, Risers: []Mover{}, Fallers: []Mover{}, Relative: []Mover{}}
		slices.SortStableFunc(movers, func(a, b Mover) int { return cmpDesc(a.Change, b.Change) })
		for _, m := range movers {
			if m.Change > 0 && len(dm.Risers) < q.Limit {
				dm.Risers = append(dm.Risers, m)
			}
		}
		for _, m := range slices.Backward(movers) {
			if m.Change < 0 && len(dm.Fallers) < q.Limit {
				dm.Fallers = append(dm.Fallers, m)
			}
		}
		rel := slices.DeleteFunc(slices.Clone(movers), func(m Mover) bool {
			return m.ChangePct == nil || m.Change == 0 || math.Min(m.Current, m.Previous) < out.MinVolume
		})
		slices.SortStableFunc(rel, func(a, b Mover) int { return cmpDesc(math.Abs(*a.ChangePct), math.Abs(*b.ChangePct)) })
		dm.Relative = append(dm.Relative, rel[:min(len(rel), q.Limit)]...)
		out.Dimensions = append(out.Dimensions, dm)
	}
	return out, nil
}

// moversOf joins the per-value results of two periods; values below minVolume in both periods are noise.
func moversOf(cur, prev *Result, minVolume, totalChange float64) []Mover {
	byValue := map[string]*Mover{}
	var order []string
	add := func(r *Result, current bool) {
		for _, row := range r.Rows {
			v, _ := row[0].(string)
			m := byValue[v]
			if m == nil {
				m = &Mover{Value: v}
				byValue[v] = m
				order = append(order, v)
			}
			if current {
				m.Current = toFloat(row[1])
			} else {
				m.Previous = toFloat(row[1])
			}
		}
	}
	add(cur, true)
	add(prev, false)
	var out []Mover
	for _, v := range order {
		m := *byValue[v]
		if math.Max(m.Current, m.Previous) < minVolume {
			continue
		}
		m.Change = m.Current - m.Previous
		m.ChangePct = pct(m.Change, m.Previous)
		m.Contribution = pct(m.Change, totalChange)
		if totalChange < 0 && m.Contribution != nil { // share of a fall: a falling value contributes positively
			*m.Contribution = -*m.Contribution
		}
		out = append(out, m)
	}
	return out
}

// pct returns 100 × part / whole rounded to 0.1, or nil for whole 0.
func pct(part, whole float64) *float64 {
	if whole == 0 {
		return nil
	}
	p := math.Round(1000*part/whole) / 10
	return &p
}

func cmpDesc(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	}
	return 0
}

// toFloat converts a scanned metric value (integers, floats, decimals as float64 after normalize) to float64.
func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case uint64:
		return float64(n)
	case int64:
		return float64(n)
	case uint32:
		return float64(n)
	case int32:
		return float64(n)
	case int:
		return float64(n)
	}
	return 0
}

// ParseTimezone validates an IANA timezone the way queries accept it ("" = UTC).
func ParseTimezone(tz string) (*time.Location, error) {
	_, _, loc, _, err := parsePeriod("2026-01-01", "2026-01-01", tz, 1)
	return loc, err
}
