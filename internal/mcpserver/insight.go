package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Deterministic insights (api-mcp-design §3): statistics over semantic queries, no LLM. The client's model writes the
// narrative. get_timeseries, get_anomalies, get_forecast, explain_change, suggest_goals; aggregates only (a group
// reads its members), stats:read like query.

// TimeseriesInput is the argument of get_timeseries.
type TimeseriesInput struct {
	SiteID   uint32            `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Metrics  []string          `json:"metrics" jsonschema:"1-5 metric ids from get_catalog, e.g. [\"visitors\",\"conversions\"]."`
	From     string            `json:"from" jsonschema:"First day YYYY-MM-DD."`
	To       string            `json:"to" jsonschema:"Last day YYYY-MM-DD."`
	Interval string            `json:"interval,omitempty" jsonschema:"hour, day (default), week or month."`
	Timezone string            `json:"timezone,omitempty" jsonschema:"IANA timezone; default the site's."`
	Filters  []semantic.Filter `json:"filters,omitempty" jsonschema:"Optional filters as in query (aggregate dimensions)."`
	Compare  string            `json:"compare,omitempty" jsonschema:"previous (default: the same number of days right before), year (the same days a year earlier) or none."`
}

// TimeseriesPoint is one bucket: the metric values and, with a comparison, the values of the bucket at the same
// position in the comparison period.
type TimeseriesPoint struct {
	Date     string             `json:"date"`
	Values   map[string]float64 `json:"values"`
	Previous map[string]float64 `json:"previous,omitempty"`
}

// TimeseriesOutput is the result of get_timeseries.
type TimeseriesOutput struct {
	Interval       string            `json:"interval"`
	From           string            `json:"from"`
	To             string            `json:"to"`
	CompareFrom    string            `json:"compare_from,omitempty"`
	CompareTo      string            `json:"compare_to,omitempty"`
	Points         []TimeseriesPoint `json:"points"`
	Totals         map[string]any    `json:"totals,omitempty"`
	PreviousTotals map[string]any    `json:"previous_totals,omitempty"`
	Note           string            `json:"note,omitempty"`
}

// AnomaliesInput is the argument of get_anomalies.
type AnomaliesInput struct {
	SiteID        uint32            `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Metrics       []string          `json:"metrics,omitempty" jsonschema:"1-5 metric ids; default [\"visits\"]."`
	From          string            `json:"from,omitempty" jsonschema:"First day judged, YYYY-MM-DD; default 30 days before to."`
	To            string            `json:"to,omitempty" jsonschema:"Last day judged; default yesterday (site timezone). At most 366 days."`
	Timezone      string            `json:"timezone,omitempty" jsonschema:"IANA timezone; default the site's."`
	Filters       []semantic.Filter `json:"filters,omitempty" jsonschema:"Optional filters as in query (aggregate dimensions)."`
	Sensitivity   float64           `json:"sensitivity,omitempty" jsonschema:"k, more than 0 and at most 10 (default 3): the expected range is the median ± k × the scaled median absolute deviation; higher flags less."`
	BaselineWeeks int               `json:"baseline_weeks,omitempty" jsonschema:"Weeks of history (same weekday) the expected range is built from, 4-8 (default 6)."`
	MinChange     float64           `json:"min_change,omitempty" jsonschema:"Smallest difference from the typical value that counts, in the metric's unit; default 10% of the typical value."`
}

// Anomaly is one day whose value left its expected range.
type Anomaly struct {
	Date      string  `json:"date"`
	Metric    string  `json:"metric"`
	Value     float64 `json:"value"`
	Typical   float64 `json:"typical" doc:"Median of the same weekday in the baseline weeks."`
	Low       float64 `json:"low"`
	High      float64 `json:"high"`
	Direction string  `json:"direction" doc:"above or below the expected range."`
}

// AnomaliesOutput is the result of get_anomalies.
type AnomaliesOutput struct {
	From          string    `json:"from"`
	To            string    `json:"to"`
	Sensitivity   float64   `json:"sensitivity"`
	BaselineWeeks int       `json:"baseline_weeks"`
	Judged        int       `json:"judged" doc:"Metric-days judged."`
	Skipped       int       `json:"skipped" doc:"Metric-days with fewer than 4 baseline days (new website or app)."`
	Anomalies     []Anomaly `json:"anomalies"`
}

// ForecastInput is the argument of get_forecast.
type ForecastInput struct {
	SiteID      uint32            `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Metric      string            `json:"metric,omitempty" jsonschema:"One metric id; default visits."`
	To          string            `json:"to,omitempty" jsonschema:"Last day of the history, YYYY-MM-DD; default yesterday (site timezone)."`
	HistoryDays int               `json:"history_days,omitempty" jsonschema:"Days of history the model is fitted on, 28-365 (default 56)."`
	Horizon     int               `json:"horizon,omitempty" jsonschema:"Days to forecast after to, 1-90 (default 14)."`
	Timezone    string            `json:"timezone,omitempty" jsonschema:"IANA timezone; default the site's."`
	Filters     []semantic.Filter `json:"filters,omitempty" jsonschema:"Optional filters as in query (aggregate dimensions)."`
}

// ForecastPoint is one forecast day with its 95% interval.
type ForecastPoint struct {
	Date  string  `json:"date"`
	Value float64 `json:"value"`
	Low   float64 `json:"low"`
	High  float64 `json:"high"`
}

// ForecastOutput is the result of get_forecast.
type ForecastOutput struct {
	Metric       string             `json:"metric"`
	HistoryFrom  string             `json:"history_from"`
	HistoryTo    string             `json:"history_to"`
	Model        string             `json:"model"`
	TrendPerDay  float64            `json:"trend_per_day"`
	Weekday      map[string]float64 `json:"weekday_effect" doc:"Additive effect per weekday (Mon..Sun) against the trend."`
	ResidualSD   float64            `json:"residual_sd"`
	Points       []ForecastPoint    `json:"points"`
	HistoryTotal *float64           `json:"history_total,omitempty" doc:"Counts and amounts: the sum of the history."`
	Total        *float64           `json:"forecast_total,omitempty" doc:"Counts and amounts: the sum of the forecast."`
}

// ExplainInput is the argument of explain_change.
type ExplainInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	semantic.InsightsQuery
}

// Driver is one dimension value and its share of the total change.
type Driver struct {
	Dimension string `json:"dimension"`
	semantic.Mover
}

// DimensionShare says how much of the total change one dimension's top values explain.
type DimensionShare struct {
	Dimension string  `json:"dimension"`
	Explained float64 `json:"explained_pct" doc:"Sum of the contributions (percent of the total change) of its values that moved with the total."`
	Top       string  `json:"top_value"`
	TopShare  float64 `json:"top_value_pct" doc:"Contribution of the single biggest driver of this dimension."`
}

// ExplainOutput is the result of explain_change.
type ExplainOutput struct {
	Metric      string             `json:"metric"`
	From        string             `json:"from"`
	To          string             `json:"to"`
	CompareFrom string             `json:"compare_from"`
	CompareTo   string             `json:"compare_to"`
	Current     float64            `json:"current"`
	Previous    float64            `json:"previous"`
	Change      float64            `json:"change"`
	ChangePct   *float64           `json:"change_pct"`
	Direction   string             `json:"direction" doc:"up, down or flat."`
	Drivers     []Driver           `json:"drivers" doc:"Values that moved with the total, biggest contribution first, across dimensions."`
	Offsetting  []Driver           `json:"offsetting" doc:"Values that moved against the total, biggest first."`
	Dimensions  []DimensionShare   `json:"dimensions" doc:"Per dimension, sorted by its top value's share: where the change concentrates."`
	Annotations []sites.Annotation `json:"annotations" doc:"Notes (deploys, campaigns, outages) overlapping the two periods."`
}

// SuggestGoalsInput is the argument of suggest_goals.
type SuggestGoalsInput struct {
	SiteID   uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	From     string `json:"from,omitempty" jsonschema:"First day YYYY-MM-DD; default 30 days before to."`
	To       string `json:"to,omitempty" jsonschema:"Last day; default yesterday (site timezone)."`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone; default the site's."`
}

// GoalSuggestion is one goal candidate; Goal is set when an adnek goal can express it.
type GoalSuggestion struct {
	Source string      `json:"source" doc:"confirmation_page, custom_event, form or contact_link."`
	Value  string      `json:"value" doc:"The path, event name, form or link."`
	Visits float64     `json:"visits" doc:"Visits that reached it in the range."`
	Share  float64     `json:"share_pct" doc:"Percent of all visits."`
	Reason string      `json:"reason"`
	Goal   *sites.Goal `json:"goal,omitempty" doc:"Ready goal fields (name, match_type, match_value); absent when no goal type matches it yet."`
}

// SuggestGoalsOutput is the result of suggest_goals.
type SuggestGoalsOutput struct {
	From        string           `json:"from"`
	To          string           `json:"to"`
	Visits      float64          `json:"visits"`
	Suggestions []GoalSuggestion `json:"suggestions"`
}

const (
	timeseriesDescription   = `A metric time series of a site with its comparison period, as the UI's charts show it: one point per bucket with the values and, aligned by position, the comparison bucket's values (previous: the same number of days right before; year: the same days a year earlier; none). Returns {interval, from, to, compare_from, compare_to, points:[{date, values:{metric:value}, previous?}], totals, previous_totals, note?}. For several dimensions per bucket use query with interval.`
	anomaliesDescription    = `Find unusual days: for each day of the range and metric, the expected range from the same weekday in the last baseline_weeks weeks (median ± sensitivity × scaled median absolute deviation, at least min_change) — the method of adnek's "unusual" alerts — and list the days outside it with value, typical, low, high and direction. Statistical, not an LLM; days of a new site with fewer than 4 baseline days are skipped. Follow up with explain_change on an anomalous day against its typical weekday (compare_from/compare_to a week earlier), and list_annotations.`
	forecastDescription     = `Forecast a daily metric: a least-squares linear trend plus an additive day-of-week effect, fitted on history_days days up to to, projected horizon days ahead with a 95% interval (± 1.96 residual standard deviations, never below 0). Returns the model, trend_per_day, weekday_effect, residual_sd, points [{date, value, low, high}] and, for counts and amounts, history_total and forecast_total. A simple statistical baseline: no holidays, campaigns or saturation; say so when presenting it and widen the range for long horizons.`
	explainDescription      = `Explain why a metric changed between a period and its comparison period (default the same number of days right before): a contribution analysis over dimensions (default channel, referrer_host, utm_campaign, entry_page, page, country, device_type, browser). Returns the totals and change, drivers (dimension values that moved with the total, each with current, previous, change, change_pct and contribution = percent of the total change), offsetting values (moved against it), per dimension the share its values explain and its top value (a dimension whose top value explains most of the change is where it happened), and annotations overlapping the periods. Metric: a count or currency metric (visitors, visits, pageviews, conversions, goal:<id>:conversions, revenue, orders). Deterministic, not an LLM.` + untrustedNote
	suggestGoalsDescription = `Suggest conversion goals from a website's data: confirmation pages (paths like /thank-you, /success, /danke, /confirmation), custom events (names like signup, purchase, contact, download first), forms with submissions and mailto:/tel: links, with the visits that reached each in the range and its share of all visits. Candidates already covered by a goal (list_goals) are left out. Each suggestion with goal carries ready goal fields (name, match_type, match_value) for the user to create in Settings › Goals; forms and links have no goal type yet (track a custom event on them). Deterministic heuristics, not an LLM.` + untrustedNote
)

func (t tools) addInsight(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	mcp.AddTool(srv, &mcp.Tool{Name: "get_timeseries", Title: "Time series with comparison", Annotations: ann, Description: timeseriesDescription}, t.getTimeseries)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_anomalies", Title: "Find unusual days", Annotations: ann, Description: anomaliesDescription}, t.getAnomalies)
	mcp.AddTool(srv, &mcp.Tool{Name: "get_forecast", Title: "Forecast a metric", Annotations: ann, Description: forecastDescription}, t.getForecast)
	mcp.AddTool(srv, &mcp.Tool{Name: "explain_change", Title: "Explain a change", Annotations: ann, Description: explainDescription}, t.explainChange)
	mcp.AddTool(srv, &mcp.Tool{Name: "suggest_goals", Title: "Suggest goals", Annotations: ann, Description: suggestGoalsDescription}, t.suggestGoals)
}

// aggScope authorizes stats:read on a website, app or group and returns an aggregate-only scope (a group: its members).
func (t tools) aggScope(ctx context.Context, req *mcp.CallToolRequest, id uint32) (authz.Principal, sites.Site, semantic.Scope, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, id)
	if err != nil {
		return p, sites.Site{}, semantic.Scope{}, err
	}
	site := list[0]
	if list, _, err = t.expand(ctx, p, list); err != nil {
		return p, site, semantic.Scope{}, err
	}
	scope := semantic.Scope{OrgID: site.OrgID}
	for _, s := range list {
		scope.SiteIDs = append(scope.SiteIDs, s.ID)
	}
	return p, site, scope, nil
}

// run runs q on scope's sites; errors become tool errors.
func (t tools) run(ctx context.Context, scope semantic.Scope, q semantic.Query, what string) (*semantic.Result, error) {
	q.SiteIDs = scope.SiteIDs
	res, err := t.o.Engine.Run(ctx, scope, q)
	if err != nil {
		return nil, reportError(ctx, what, err)
	}
	return res, nil
}

// num converts a scanned metric value to float64 (nil, NaN and non-numbers are 0).
func num(v any) float64 {
	f, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// day parses a YYYY-MM-DD day.
func day(s, field string) (time.Time, error) {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return d, fmt.Errorf("%s must be a day YYYY-MM-DD", field)
	}
	return d, nil
}

// yesterday is the last complete day in tz.
func yesterday(tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return time.Now().In(loc).AddDate(0, 0, -1).Format(time.DateOnly)
}

// series maps day (row[0]) to each metric's value in rows of an interval query with metrics after the date column.
func series(res *semantic.Result, metrics []string) map[string][]float64 {
	out := map[string][]float64{}
	for _, row := range res.Rows {
		if len(row) != len(metrics)+1 {
			continue
		}
		vs := make([]float64, len(metrics))
		for i := range metrics {
			vs[i] = num(row[i+1])
		}
		d := fmt.Sprint(row[0]) // "YYYY-MM-DD" for day buckets
		out[d[:min(10, len(d))]] = vs
	}
	return out
}

func (t tools) getTimeseries(ctx context.Context, req *mcp.CallToolRequest, in TimeseriesInput) (*mcp.CallToolResult, TimeseriesOutput, error) {
	if len(in.Metrics) == 0 || len(in.Metrics) > 5 {
		return nil, TimeseriesOutput{}, errors.New("metrics: 1-5 metric ids")
	}
	_, site, scope, err := t.aggScope(ctx, req, in.SiteID)
	if err != nil {
		return nil, TimeseriesOutput{}, err
	}
	q := semantic.Query{From: in.From, To: in.To, Timezone: cmp.Or(in.Timezone, site.Timezone), Metrics: in.Metrics,
		Interval: cmp.Or(in.Interval, "day"), Filters: in.Filters, Totals: true, Limit: 10000}
	if in.Compare != "none" {
		from, err := day(in.From, "from")
		if err != nil {
			return nil, TimeseriesOutput{}, err
		}
		to, err := day(in.To, "to")
		if err != nil {
			return nil, TimeseriesOutput{}, err
		}
		switch in.Compare {
		case "", "previous":
			n := int(to.Sub(from).Hours()/24) + 1
			q.CompareFrom, q.CompareTo = from.AddDate(0, 0, -n).Format(time.DateOnly), from.AddDate(0, 0, -1).Format(time.DateOnly)
		case "year":
			q.CompareFrom, q.CompareTo = from.AddDate(-1, 0, 0).Format(time.DateOnly), to.AddDate(-1, 0, 0).Format(time.DateOnly)
		default:
			return nil, TimeseriesOutput{}, errors.New("compare must be previous, year or none")
		}
	}
	res, err := t.run(ctx, scope, q, "time series")
	if err != nil {
		return nil, TimeseriesOutput{}, err
	}
	out := TimeseriesOutput{Interval: q.Interval, From: q.From, To: q.To, Points: []TimeseriesPoint{}, Totals: res.Totals}
	point := func(row []any) map[string]float64 {
		m := map[string]float64{}
		for i, id := range in.Metrics {
			if i+1 < len(row) {
				m[id] = num(row[i+1])
			}
		}
		return m
	}
	for _, row := range res.Rows {
		out.Points = append(out.Points, TimeseriesPoint{Date: fmt.Sprint(row[0]), Values: point(row)})
	}
	if c := res.Comparison; c != nil {
		out.CompareFrom, out.CompareTo, out.PreviousTotals, out.Note = c.From, c.To, c.Totals, c.Note
		for i := range min(len(out.Points), len(c.Rows)) {
			out.Points[i].Previous = point(c.Rows[i])
		}
	}
	return nil, out, nil
}

func (t tools) getAnomalies(ctx context.Context, req *mcp.CallToolRequest, in AnomaliesInput) (*mcp.CallToolResult, AnomaliesOutput, error) {
	metrics := in.Metrics
	if len(metrics) == 0 {
		metrics = []string{"visits"}
	}
	k, weeks := cmp.Or(in.Sensitivity, 3), cmp.Or(in.BaselineWeeks, 6)
	switch {
	case len(metrics) > 5:
		return nil, AnomaliesOutput{}, errors.New("metrics: at most 5")
	case k <= 0 || k > 10:
		return nil, AnomaliesOutput{}, errors.New("sensitivity must be more than 0 and at most 10")
	case weeks < 4 || weeks > 8:
		return nil, AnomaliesOutput{}, errors.New("baseline_weeks must be 4-8")
	}
	_, site, scope, err := t.aggScope(ctx, req, in.SiteID)
	if err != nil {
		return nil, AnomaliesOutput{}, err
	}
	tz := cmp.Or(in.Timezone, site.Timezone)
	to, err := day(cmp.Or(in.To, yesterday(tz)), "to")
	if err != nil {
		return nil, AnomaliesOutput{}, err
	}
	from := to.AddDate(0, 0, -29)
	if in.From != "" {
		if from, err = day(in.From, "from"); err != nil {
			return nil, AnomaliesOutput{}, err
		}
	}
	if from.After(to) || to.Sub(from) > 365*24*time.Hour {
		return nil, AnomaliesOutput{}, errors.New("from..to must be 1-366 days")
	}
	start := from.AddDate(0, 0, -7*weeks)
	res, err := t.run(ctx, scope, semantic.Query{From: start.Format(time.DateOnly), To: to.Format(time.DateOnly), Timezone: tz,
		Metrics: metrics, Interval: "day", Filters: in.Filters, Limit: 10000}, "anomalies")
	if err != nil {
		return nil, AnomaliesOutput{}, err
	}
	vals := series(res, metrics)
	first := t.firstDay(ctx, site, tz) // baseline days before the first event are no history
	out := AnomaliesOutput{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Sensitivity: k, BaselineWeeks: weeks, Anomalies: []Anomaly{}}
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		for i, m := range metrics {
			var base []float64
			for w := 1; w <= weeks; w++ {
				if b := d.AddDate(0, 0, -7*w); !b.Before(first) {
					base = append(base, at(vals, b, i))
				}
			}
			band, ok := notify.Expected(base, k, in.MinChange)
			if !ok {
				out.Skipped++
				continue
			}
			if in.MinChange == 0 {
				band, _ = notify.Expected(base, k, band.Typical/10)
			}
			out.Judged++
			v := at(vals, d, i)
			if v < band.Low || v > band.High {
				out.Anomalies = append(out.Anomalies, Anomaly{Date: d.Format(time.DateOnly), Metric: m, Value: v, Typical: band.Typical,
					Low: band.Low, High: band.High, Direction: map[bool]string{true: "above", false: "below"}[v > band.High]})
			}
		}
	}
	return nil, out, nil
}

// at is metric i on day d (absent days are 0).
func at(vals map[string][]float64, d time.Time, i int) float64 {
	if v, ok := vals[d.Format(time.DateOnly)]; ok {
		return v[i]
	}
	return 0
}

// firstDay is the site's first event day in tz; zero when unknown (groups, no activity source).
func (t tools) firstDay(ctx context.Context, s sites.Site, tz string) time.Time {
	if t.activity == nil {
		return time.Time{}
	}
	m, err := t.activity(ctx, s.OrgID)
	if err != nil || m[s.ID].FirstEventAt.IsZero() {
		return time.Time{}
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	d, _ := time.Parse(time.DateOnly, m[s.ID].FirstEventAt.In(loc).Format(time.DateOnly))
	return d
}

func (t tools) getForecast(ctx context.Context, req *mcp.CallToolRequest, in ForecastInput) (*mcp.CallToolResult, ForecastOutput, error) {
	metric, n, h := cmp.Or(in.Metric, "visits"), cmp.Or(in.HistoryDays, 56), cmp.Or(in.Horizon, 14)
	if n < 28 || n > 365 || h < 1 || h > 90 {
		return nil, ForecastOutput{}, errors.New("history_days must be 28-365 and horizon 1-90")
	}
	_, site, scope, err := t.aggScope(ctx, req, in.SiteID)
	if err != nil {
		return nil, ForecastOutput{}, err
	}
	tz := cmp.Or(in.Timezone, site.Timezone)
	to, err := day(cmp.Or(in.To, yesterday(tz)), "to")
	if err != nil {
		return nil, ForecastOutput{}, err
	}
	from := to.AddDate(0, 0, 1-n)
	if f := t.firstDay(ctx, site, tz); f.After(from) { // no history before the first event
		from = f
	}
	if n = int(to.Sub(from).Hours()/24) + 1; n < 28 {
		return nil, ForecastOutput{}, errors.New("a forecast needs at least 28 days of data")
	}
	res, err := t.run(ctx, scope, semantic.Query{From: from.Format(time.DateOnly), To: to.Format(time.DateOnly), Timezone: tz,
		Metrics: []string{metric}, Interval: "day", Filters: in.Filters, Limit: 10000}, "forecast")
	if err != nil {
		return nil, ForecastOutput{}, err
	}
	vals := series(res, []string{metric})
	y := make([]float64, n)
	for i := range y {
		y[i] = at(vals, from.AddDate(0, 0, i), 0)
	}
	f := fitTrendWeekday(y, int(from.Weekday()))
	out := ForecastOutput{Metric: metric, HistoryFrom: from.Format(time.DateOnly), HistoryTo: to.Format(time.DateOnly),
		Model: "least-squares linear trend + additive day-of-week effect, 95% interval", TrendPerDay: f.slope,
		Weekday: map[string]float64{}, ResidualSD: f.sd, Points: []ForecastPoint{}}
	for w := range 7 {
		out.Weekday[time.Weekday(w).String()[:3]] = f.week[w]
	}
	var hist, total float64
	for _, v := range y {
		hist += v
	}
	for i := range h {
		v := max(f.at(n+i), 0)
		total += v
		out.Points = append(out.Points, ForecastPoint{Date: to.AddDate(0, 0, 1+i).Format(time.DateOnly), Value: v,
			Low: max(v-1.96*f.sd, 0), High: v + 1.96*f.sd})
	}
	if u := t.unit(metric); u == semantic.UnitCount || u == semantic.UnitCurrency {
		out.HistoryTotal, out.Total = &hist, &total
	}
	return nil, out, nil
}

// unit is the catalog unit of a metric id ("" for unknown and goal metrics).
func (t tools) unit(id string) string {
	for _, m := range t.o.Catalog.Metrics() {
		if m.ID == id {
			return m.Unit
		}
	}
	if strings.HasPrefix(id, "goal:") && strings.HasSuffix(id, ":conversions") {
		return semantic.UnitCount
	}
	return ""
}

// trendWeekday is y ≈ intercept + slope·t + week[(start+t) mod 7], fitted by least squares.
type trendWeekday struct {
	intercept, slope, sd float64
	week                 [7]float64
	start                int
}

func (f trendWeekday) at(t int) float64 {
	return f.intercept + f.slope*float64(t) + f.week[(f.start+t)%7]
}

// fitTrendWeekday fits the model to the daily series y whose first day is weekday start: the weekday effects are the
// mean detrended deviation per weekday (centered), the trend a least-squares line through the deseasonalised values,
// alternated twice (enough for daily web data). sd is the residual standard deviation.
// ponytail: no holidays, changepoints or multiplicative seasonality; STL or Holt-Winters if forecasts must be sharper.
func fitTrendWeekday(y []float64, start int) trendWeekday {
	f := trendWeekday{start: start}
	n := len(y)
	for range 2 {
		var sx, sy, sxx, sxy float64
		for i, v := range y {
			x, d := float64(i), v-f.week[(start+i)%7]
			sx, sy, sxx, sxy = sx+x, sy+d, sxx+x*x, sxy+x*d
		}
		nf := float64(n)
		f.slope = (nf*sxy - sx*sy) / (nf*sxx - sx*sx)
		f.intercept = (sy - f.slope*sx) / nf
		var sum, cnt [7]float64
		for i, v := range y {
			w := (start + i) % 7
			sum[w] += v - f.intercept - f.slope*float64(i)
			cnt[w]++
		}
		var mean float64
		for w := range 7 {
			f.week[w] = sum[w] / max(cnt[w], 1)
			mean += f.week[w] / 7
		}
		for w := range 7 {
			f.week[w] -= mean
		}
	}
	var ss float64
	for i, v := range y {
		ss += (v - f.at(i)) * (v - f.at(i))
	}
	f.sd = math.Sqrt(ss / float64(max(n-2, 1)))
	return f
}

func (t tools) explainChange(ctx context.Context, req *mcp.CallToolRequest, in ExplainInput) (*mcp.CallToolResult, ExplainOutput, error) {
	p, site, scope, err := t.aggScope(ctx, req, in.SiteID)
	if err != nil {
		return nil, ExplainOutput{}, err
	}
	q := in.InsightsQuery
	q.SiteIDs, q.Timezone, q.Limit = scope.SiteIDs, cmp.Or(q.Timezone, site.Timezone), 20
	ins, err := t.o.Catalog.RunInsights(ctx, t.o.Engine.Run, scope, q)
	if err != nil {
		return nil, ExplainOutput{}, reportError(ctx, "explain change", err)
	}
	out := ExplainOutput{Metric: ins.Metric, From: ins.From, To: ins.To, CompareFrom: ins.CompareFrom, CompareTo: ins.CompareTo,
		Current: ins.Current, Previous: ins.Previous, Change: ins.Current - ins.Previous, ChangePct: ins.ChangePct,
		Direction: "flat", Drivers: []Driver{}, Offsetting: []Driver{}, Dimensions: []DimensionShare{}, Annotations: []sites.Annotation{}}
	sign := 0.0
	switch {
	case out.Change > 0:
		out.Direction, sign = "up", 1
	case out.Change < 0:
		out.Direction, sign = "down", -1
	}
	for _, dm := range ins.Dimensions {
		with, against := dm.Risers, dm.Fallers
		if sign < 0 {
			with, against = dm.Fallers, dm.Risers
		}
		share := DimensionShare{Dimension: dm.Dimension}
		for _, m := range with {
			m.Value = clean(m.Value)
			out.Drivers = append(out.Drivers, Driver{dm.Dimension, m})
			if m.Contribution != nil {
				share.Explained += *m.Contribution
				if *m.Contribution > share.TopShare {
					share.Top, share.TopShare = m.Value, *m.Contribution
				}
			}
		}
		for _, m := range against {
			m.Value = clean(m.Value)
			out.Offsetting = append(out.Offsetting, Driver{dm.Dimension, m})
		}
		if sign != 0 {
			out.Dimensions = append(out.Dimensions, share)
		}
	}
	byChange := func(a, b Driver) int { return cmp.Compare(math.Abs(b.Change), math.Abs(a.Change)) }
	slices.SortStableFunc(out.Drivers, byChange)
	slices.SortStableFunc(out.Offsetting, byChange)
	slices.SortStableFunc(out.Dimensions, func(a, b DimensionShare) int { return cmp.Compare(b.TopShare, a.TopShare) })
	out.Drivers, out.Offsetting = out.Drivers[:min(len(out.Drivers), 15)], out.Offsetting[:min(len(out.Offsetting), 5)]
	if t.o.Explore != nil {
		if as, err := t.o.Explore.ListAnnotations(ctx, site.OrgID, append([]uint32{site.ID}, scope.SiteIDs...),
			min(out.CompareFrom, out.From), max(out.To, out.CompareTo), api.SegmentOwner(p)); err == nil && as != nil {
			out.Annotations = as
		}
	}
	tr, err := untrustedResult(out, []string{"drivers.value", "offsetting.value", "dimensions.top_value", "annotations.note"})
	return tr, out, err
}

// Goal candidate patterns (paths and event names, case-insensitive).
var (
	confirmPath    = regexp.MustCompile(`(?i)(thank|danke|merci|gracias|success|confirm|bestaetig|bestätig|complete|order-received|welcome|vielen-dank)`)
	conversionName = regexp.MustCompile(`(?i)(sign.?up|register|regist|purchase|buy|order|checkout|subscribe|newsletter|contact|lead|submit|download|demo|trial|book|quote|request|apply|install)`)
)

func (t tools) suggestGoals(ctx context.Context, req *mcp.CallToolRequest, in SuggestGoalsInput) (*mcp.CallToolResult, SuggestGoalsOutput, error) {
	_, site, scope, err := t.websiteScope(ctx, req, in.SiteID, "goal suggestions")
	if err != nil {
		return nil, SuggestGoalsOutput{}, err
	}
	scope.VisitorLevel = false
	tz := cmp.Or(in.Timezone, site.Timezone)
	to := cmp.Or(in.To, yesterday(tz))
	toDay, err := day(to, "to")
	if err != nil {
		return nil, SuggestGoalsOutput{}, err
	}
	from := cmp.Or(in.From, toDay.AddDate(0, 0, -29).Format(time.DateOnly))
	base := semantic.Query{From: from, To: to, Timezone: tz, Limit: 1000}
	total, err := t.run(ctx, scope, semantic.Query{From: from, To: to, Timezone: tz, Metrics: []string{"visits"}}, "goal suggestions")
	if err != nil {
		return nil, SuggestGoalsOutput{}, err
	}
	pq := base
	pq.Metrics, pq.Dimensions = []string{"visits"}, []string{"page"}
	pages, err := t.run(ctx, scope, pq, "goal suggestions")
	if err != nil {
		return nil, SuggestGoalsOutput{}, err
	}
	eq := base
	eq.Metrics, eq.Dimensions, eq.Limit = []string{"visits", "events", "outlinks"}, []string{"event_name"}, 200
	events, err := t.run(ctx, scope, eq, "goal suggestions")
	if err != nil {
		return nil, SuggestGoalsOutput{}, err
	}
	out := SuggestGoalsOutput{From: from, To: to, Suggestions: []GoalSuggestion{}}
	if len(total.Rows) > 0 && len(total.Rows[0]) > 0 {
		out.Visits = num(total.Rows[0][0])
	}
	covered := map[string]bool{} // match_type + value of existing goals
	if t.o.Goals != nil {
		if gs, err := t.o.Goals.ListGoalsBySite(ctx, site.OrgID, site.ID); err == nil {
			for _, g := range gs {
				covered[g.MatchType+" "+g.MatchValue] = true
			}
		}
	}
	add := func(src, value string, visits float64, reason string, g *sites.Goal) {
		if g != nil && covered[g.MatchType+" "+g.MatchValue] || len(out.Suggestions) >= 20 {
			return
		}
		s := GoalSuggestion{Source: src, Value: clean(value), Visits: visits, Reason: reason, Goal: g}
		if out.Visits > 0 {
			s.Share = math.Round(1000*visits/out.Visits) / 10
		}
		out.Suggestions = append(out.Suggestions, s)
	}
	goal := func(name, mt, v string) *sites.Goal {
		return &sites.Goal{SiteID: site.ID, Name: clean(name), MatchType: mt, MatchValue: v, ValueMode: "fixed"}
	}
	for _, row := range pages.Rows {
		if p, ok := row[0].(string); ok && confirmPath.MatchString(p) {
			add("confirmation_page", p, num(row[1]), "the path reads like a page shown after a completed action",
				goal("Reached "+p, sites.MatchPathEquals, clean(p)))
		}
	}
	// Custom events: conversion-like names first, then the most used ones; outlinks to mailto:/tel: as contact links.
	type ev struct {
		name           string
		visits, events float64
		conv           bool
	}
	var evs []ev
	for _, row := range events.Rows {
		name, _ := row[0].(string)
		switch {
		case num(row[2]) > 0 && name != "" && !strings.HasPrefix(name, "goal:"):
			evs = append(evs, ev{name, num(row[1]), num(row[2]), conversionName.MatchString(name)})
		case num(row[3]) > 0 && (strings.HasPrefix(name, "mailto:") || strings.HasPrefix(name, "tel:")):
			add("contact_link", name, num(row[1]), "clicks on an email or phone link; send a custom event on the click to make it a goal", nil)
		}
	}
	slices.SortStableFunc(evs, func(a, b ev) int {
		if a.conv != b.conv {
			return map[bool]int{true: -1, false: 1}[a.conv]
		}
		return cmp.Compare(b.visits, a.visits)
	})
	for _, e := range evs[:min(len(evs), 10)] {
		reason := "a custom event the website sends"
		if e.conv {
			reason = "a custom event whose name reads like a conversion"
		}
		add("custom_event", e.name, e.visits, reason, goal(e.name, sites.MatchEventName, clean(e.name)))
	}
	if t.o.Forms != nil {
		if fr, err := t.o.Forms(ctx, site.OrgID, site.ID, semantic.FormsQuery{From: from, To: to, Timezone: tz}); err == nil {
			for _, f := range fr.Forms[:min(len(fr.Forms), 5)] {
				if f.Submissions > 0 {
					add("form", f.Form+" on "+f.Page, float64(f.Submissions), "a form with submissions (count of submits, not visits); a path_equals goal on the page after the submit, or a custom event on submit, tracks it", nil)
				}
			}
		}
	}
	tr, err := untrustedResult(out, []string{"suggestions.value", "suggestions.goal.name", "suggestions.goal.match_value"})
	return tr, out, err
}
