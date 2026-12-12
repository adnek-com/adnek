package notify

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Window is a half-open period [Start, End).
type Window struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// periodKind maps report periods to window kinds.
var periodKind = map[string]string{Daily: PeriodDay, Weekly: PeriodWeek, Monthly: "month"}

// periodAt returns the period of kind (hour, day, week, month) that contains t, in loc. Weeks start on Monday.
func periodAt(kind string, t time.Time, loc *time.Location) Window {
	l := t.In(loc)
	day := func(d int) time.Time { return time.Date(l.Year(), l.Month(), d, 0, 0, 0, 0, loc) }
	switch kind {
	case PeriodHour:
		s := time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), 0, 0, 0, loc)
		if s.After(t) { // DST fall-back: the wall-clock hour maps to its later instant
			s = s.Add(-time.Hour)
		}
		return Window{s, s.Add(time.Hour)}
	case PeriodWeek:
		wd := (int(l.Weekday()) + 6) % 7
		return Window{day(l.Day() - wd), day(l.Day() - wd + 7)}
	case "month":
		return Window{day(1), time.Date(l.Year(), l.Month()+1, 1, 0, 0, 0, 0, loc)}
	default:
		return Window{day(l.Day()), day(l.Day() + 1)}
	}
}

// before returns the period of kind just before w.
func before(kind string, w Window, loc *time.Location) Window {
	return periodAt(kind, w.Start.Add(-time.Nanosecond), loc)
}

// lastComplete returns the last period of kind that ended at or before t.
func lastComplete(kind string, t time.Time, loc *time.Location) Window {
	return before(kind, periodAt(kind, t, loc), loc)
}

// key is the bucket label the semantic engine returns for w's start: RFC 3339 in loc for hours, else the day.
func key(kind string, w Window, loc *time.Location) string {
	if kind == PeriodHour {
		return w.Start.In(loc).Format(time.RFC3339)
	}
	return w.Start.In(loc).Format(time.DateOnly)
}

// days returns the From/To days of a query covering [from, to) in loc.
func days(from, to time.Time, loc *time.Location) (string, string) {
	return from.In(loc).Format(time.DateOnly), to.Add(-time.Nanosecond).In(loc).Format(time.DateOnly)
}

// holds reports whether an alert condition holds for value cur and the previous period's prev (nil: unknown).
// Change conditions use percentage points for percent metrics (pp), else percent of prev; prev = 0 never fires.
func holds(cond string, threshold, cur float64, prev *float64, pp bool) bool {
	switch cond {
	case Above:
		return cur > threshold
	case Below:
		return cur < threshold
	case ChangePctUp, ChangePctDown:
		if prev == nil {
			return false
		}
		d := cur - *prev
		if cond == ChangePctDown {
			d = -d
		}
		if pp {
			return d >= threshold
		}
		return *prev > 0 && d / *prev * 100 >= threshold
	}
	return false
}

// percentMetric reports whether a metric's unit is percent (bounce_rate, conversion_rate, goal:<id>:conversion_rate).
func percentMetric(cat *semantic.Catalog, id string) bool {
	if strings.HasSuffix(id, ":conversion_rate") {
		return true
	}
	for _, m := range cat.Metrics() {
		if m.ID == id {
			return m.Unit == semantic.UnitPercent
		}
	}
	return false
}

// Point is one evaluated period of an alert preview.
type Point struct {
	Start time.Time `json:"start"`
	Value float64   `json:"value"`
	Fired bool      `json:"fired" doc:"The alert would have fired for this period (crossed into the condition)."`
	Holds bool      `json:"holds" doc:"The condition held for this period."`
}

// simulate runs the alert state machine over consecutive period values: it fires when the condition starts to
// hold and resolves when it stops, exactly as the job does.
func simulate(cond string, threshold float64, values []float64, pp bool) (holdsAt, firedAt []bool) {
	holdsAt, firedAt = make([]bool, len(values)), make([]bool, len(values))
	firing := false
	for i, v := range values {
		var prev *float64
		if i > 0 {
			prev = &values[i-1] //nolint:gosec // G602 false positive: guarded by i > 0
		}
		h := holds(cond, threshold, v, prev, pp)
		holdsAt[i], firedAt[i] = h, h && !firing
		firing = h
	}
	return holdsAt, firedAt
}

// scope is the aggregate-only scope of system queries for one org's sites: never visitor-level data.
func scope(orgID uint32, siteIDs ...uint32) semantic.Scope {
	return semantic.Scope{OrgID: orgID, SiteIDs: siteIDs}
}

// series returns the alert metric per period for every period of kind in [from, to), zero-filled, oldest first.
func (s *Service) series(ctx context.Context, site sites.Site, r AlertRule, from, to time.Time, loc *time.Location) ([]Window, []float64, error) {
	fs, err := Filters(s.Catalog, r.Filter)
	if err != nil {
		return nil, nil, err
	}
	f, t := days(from, to, loc)
	res, err := s.Runner.Run(ctx, scope(site.OrgID, site.ID), semantic.Query{
		SiteIDs: []uint32{site.ID}, From: f, To: t, Timezone: loc.String(), Metrics: []string{r.Metric},
		Interval: r.Period, Filters: fs, Limit: 10000,
	})
	if err != nil {
		return nil, nil, err
	}
	byKey := map[string]float64{}
	for _, row := range res.Rows {
		if len(row) == 2 {
			byKey[fmt.Sprint(row[0])] = number(row[1])
		}
	}
	var ws []Window
	var vs []float64
	for w := periodAt(r.Period, from, loc); w.Start.Before(to); w = periodAt(r.Period, w.End, loc) {
		ws = append(ws, w)
		vs = append(vs, byKey[key(r.Period, w, loc)])
	}
	return ws, vs, nil
}

// number converts a scanned metric value to float64 (nil and NaN are 0).
func number(v any) float64 {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint64:
		f = float64(n)
	case int32:
		f = float64(n)
	case uint32:
		f = float64(n)
	case int:
		f = float64(n)
	case uint8:
		f = float64(n)
	case int8:
		f = float64(n)
	case uint16:
		f = float64(n)
	case int16:
		f = float64(n)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// Preview is what an alert rule would have done recently.
type Preview struct {
	Points []Point `json:"points" nullable:"false"`
	Fires  int     `json:"fires" doc:"How often the alert would have fired."`
	Days   int     `json:"days" doc:"Length of the simulated range in days."`
}

// previewDays is the simulated range per period: hourly 7 days, daily 30 days, weekly 12 weeks.
var previewDays = map[string]int{PeriodHour: 7, PeriodDay: 30, PeriodWeek: 84}

// PreviewAlert simulates rule on site over the recent complete periods.
func (s *Service) PreviewAlert(ctx context.Context, site sites.Site, r AlertRule) (Preview, error) {
	if err := ValidateRule(s.Catalog, r); err != nil {
		return Preview{}, err
	}
	loc, err := siteLocation(site)
	if err != nil {
		return Preview{}, err
	}
	last := lastComplete(r.Period, s.now(), loc)
	n := previewDays[r.Period]
	from := periodAt(r.Period, last.End.AddDate(0, 0, -n), loc).Start
	ws, vs, err := s.series(ctx, site, r, from, last.End, loc)
	if err != nil {
		return Preview{}, err
	}
	h, fired := simulate(r.Condition, r.Threshold, vs, percentMetric(s.Catalog, r.Metric))
	out := Preview{Points: make([]Point, len(ws)), Days: n}
	for i, w := range ws {
		out.Points[i] = Point{Start: w.Start, Value: vs[i], Fired: fired[i], Holds: h[i]}
		if fired[i] {
			out.Fires++
		}
	}
	return out, nil
}

func siteLocation(site sites.Site) (*time.Location, error) {
	tz := site.Timezone
	if tz == "" {
		tz = "UTC"
	}
	return location(tz)
}

// evaluateAlert checks the last complete period of a (not yet evaluated) and records the outcome: a state change
// enqueues "fired" or "resolved" deliveries in the same transaction. evaluated is false when nothing was due.
func (s *Service) evaluateAlert(ctx context.Context, a Alert, site sites.Site, now time.Time) (evaluated bool, err error) {
	loc, err := siteLocation(site)
	if err != nil {
		return false, err
	}
	cur := lastComplete(a.Period, now.Add(-settle), loc)
	if a.LastPeriod != nil && !cur.Start.After(*a.LastPeriod) {
		return false, nil
	}
	prev := before(a.Period, cur, loc)
	_, vs, err := s.series(ctx, site, a.AlertRule, prev.Start, cur.End, loc)
	if err != nil {
		return false, err
	}
	if len(vs) != 2 {
		return false, fmt.Errorf("alert %d: got %d periods, want 2", a.ID, len(vs))
	}
	value := vs[1]
	h := holds(a.Condition, a.Threshold, value, &vs[0], percentMetric(s.Catalog, a.Metric))
	e := AlertEvaluation{OrgID: a.OrgID, ID: a.ID, State: a.State, Value: &value, Period: cur.Start, LastFiredAt: a.LastFiredAt}
	var event string
	switch {
	case h && a.State != StateFiring:
		e.State, e.LastFiredAt, event = StateFiring, &now, EventFired
	case !h && a.State == StateFiring:
		e.State, event = StateOK, EventResolved
	}
	var ds []Delivery
	if event != "" {
		notice := func(lang string) notice { return s.alertNotice(ctx, a, site, event, cur, value, vs[0], loc, lang) }
		if ds, err = s.alertDeliveries(ctx, a, site, event, notice, now); err != nil {
			return false, err
		}
	}
	return true, s.Store.RecordAlert(ctx, e, ds)
}

// settle is how long after a period ends it is evaluated: late events (ingest batches, retries) land first.
// ponytail: fixed; make it configurable if a deployment's ingest lag is larger.
const settle = 10 * time.Minute
