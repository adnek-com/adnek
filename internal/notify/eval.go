package notify

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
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

// fires runs the alert state machine over consecutive periods: it fires when the condition starts to hold and
// resolves when it stops, exactly as the job does.
func fires(holdsAt []bool) []bool {
	out := make([]bool, len(holdsAt))
	firing := false
	for i, h := range holdsAt {
		out[i], firing = h && !firing, h
	}
	return out
}

// Band is the range an unusual alert expects: the median of the baseline periods ± max(k × scaled MAD, min change).
type Band struct {
	Typical float64 `json:"typical" doc:"Median of the baseline periods."`
	Low     float64 `json:"low" doc:"Lowest value that is not unusual (never below 0)."`
	High    float64 `json:"high" doc:"Highest value that is not unusual."`
}

// madScale turns the median absolute deviation into a robust estimate of the standard deviation (normal data), so
// k reads like a z-score: k = 3 flags about 3 in 1000 periods of a steady series.
const madScale = 1.4826

// minBaseline is the least number of baseline periods an unusual alert needs before it judges a value.
const minBaseline = 4

// Expected computes the band of base with sensitivity k and floor minChange; ok is false with fewer than
// minBaseline values. A flat series has MAD 0, so the floor alone sets the width: tiny or steady sites don't flap.
func Expected(base []float64, k, minChange float64) (b Band, ok bool) {
	if len(base) < minBaseline {
		return Band{}, false
	}
	m := median(base)
	dev := make([]float64, len(base))
	for i, x := range base {
		dev[i] = math.Abs(x - m)
	}
	w := max(k*madScale*median(dev), minChange)
	return Band{Typical: m, Low: max(m-w, 0), High: m + w}, true
}

// outside reports whether x is unusual for b (the bounds themselves are not).
func (b Band) outside(x float64) bool { return x < b.Low || x > b.High }

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// baselineWindows are the periods an unusual rule compares w with: the same period of the week (weekday, and
// hour for hourly rules; the weeks before for weekly rules) in each of the last weeks() weeks, newest first.
func baselineWindows(r AlertRule, w Window, loc *time.Location) []Window {
	out := make([]Window, r.weeks())
	for i := range out {
		out[i] = periodAt(r.Period, w.Start.In(loc).AddDate(0, 0, -7*(i+1)), loc)
	}
	return out
}

// lookback returns the start of the data needed to judge period w: the previous period, or the oldest baseline week.
func lookback(r AlertRule, w Window, loc *time.Location) time.Time {
	if r.Condition == Unusual {
		ws := baselineWindows(r, w, loc)
		return ws[len(ws)-1].Start
	}
	return before(r.Period, w, loc).Start
}

// verdict is the outcome of a rule for one period, with what a message shows next to the value.
type verdict struct {
	holds  bool
	prev   *float64              // threshold and change rules: the previous period's value
	band   *Band                 // unusual: the expected range; nil while the history is too short
	last   *time.Time            // tracking_stopped: the latest event; nil before the first one
	groups []semantic.ErrorGroup // new_error_group: the new and regressed groups of the period
}

// judge decides metric rule r for period w from values keyed by period start (absent = 0). Unusual rules use only
// baseline periods that start at or after first, the site's first event (zero: all), so a new site's empty weeks
// never count as its normal.
func judge(r AlertRule, w Window, vals map[int64]float64, first time.Time, loc *time.Location, pp bool) verdict {
	cur := vals[w.Start.Unix()]
	if r.Condition == Unusual {
		var base []float64
		for _, b := range baselineWindows(r, w, loc) {
			if !b.Start.Before(first) {
				base = append(base, vals[b.Start.Unix()])
			}
		}
		band, ok := Expected(base, r.Threshold, r.MinChange)
		if !ok {
			return verdict{}
		}
		return verdict{holds: band.outside(cur), band: &band}
	}
	prev := vals[before(r.Period, w, loc).Start.Unix()]
	return verdict{holds: holds(r.Condition, r.Threshold, cur, &prev, pp), prev: &prev}
}

// stopped decides a tracking_stopped rule at now from the site's latest event (nil: none yet, never holds) and
// returns the hours since that event as the value.
func stopped(r AlertRule, last *time.Time, now time.Time) (verdict, *float64) {
	if last == nil {
		return verdict{}, nil
	}
	gap := now.Sub(*last)
	h := math.Round(gap.Hours()*10) / 10
	return verdict{holds: gap >= time.Duration(r.Threshold*float64(time.Hour)), last: last}, &h
}

// activity returns the site's first and latest event (a group's: of any member); ok is false before the first event.
func (s *Service) activity(ctx context.Context, site sites.Site) (a sites.Activity, ok bool, err error) {
	if s.Activity == nil {
		return a, false, errors.New("site activity is not available")
	}
	ids, err := s.members(ctx, site)
	if err != nil {
		return a, false, err
	}
	m, err := s.Activity(ctx, site.OrgID, ids...)
	if err != nil {
		return a, false, err
	}
	for _, id := range ids {
		if b, has := m[id]; has {
			if !ok || b.FirstEventAt.Before(a.FirstEventAt) {
				a.FirstEventAt = b.FirstEventAt
			}
			if b.LastEventAt.After(a.LastEventAt) {
				a.LastEventAt = b.LastEventAt
			}
			ok = true
		}
	}
	return a, ok, nil
}

// firstEvent is the site's first event for unusual baselines; zero (use all history) when unknown.
func (s *Service) firstEvent(ctx context.Context, r AlertRule, site sites.Site) time.Time {
	if r.Condition != Unusual || s.Activity == nil {
		return time.Time{}
	}
	a, ok, err := s.activity(ctx, site)
	if err != nil || !ok {
		return time.Time{}
	}
	return a.FirstEventAt
}

// check judges metric rule r for period cur on site: one semantic query over cur and its lookback.
func (s *Service) check(ctx context.Context, r AlertRule, site sites.Site, cur Window, loc *time.Location) (float64, verdict, error) {
	ws, vs, err := s.series(ctx, site, r, lookback(r, cur, loc), cur.End, loc)
	if err != nil {
		return 0, verdict{}, err
	}
	vals := byStart(ws, vs)
	v := judge(r, cur, vals, s.firstEvent(ctx, r, site), loc, percentMetric(s.Catalog, r.Metric))
	return vals[cur.Start.Unix()], v, nil
}

// checkStopped judges a tracking_stopped rule on site at now from the site's latest event.
func (s *Service) checkStopped(ctx context.Context, r AlertRule, site sites.Site, now time.Time) (verdict, *float64, error) {
	act, ok, err := s.activity(ctx, site)
	if err != nil {
		return verdict{}, nil, err
	}
	var last *time.Time
	if ok {
		last = &act.LastEventAt
	}
	v, value := stopped(r, last, now)
	return v, value, nil
}

// byStart keys period values by their start (Unix seconds).
func byStart(ws []Window, vs []float64) map[int64]float64 {
	m := make(map[int64]float64, len(ws))
	for i, w := range ws {
		m[w.Start.Unix()] = vs[i]
	}
	return m
}

// scope is the aggregate-only scope of system queries for one org's sites: never visitor-level data.
func scope(orgID uint32, siteIDs ...uint32) semantic.Scope {
	return semantic.Scope{OrgID: orgID, SiteIDs: siteIDs}
}

// expand replaces the groups in list by their member sites (sites.ExpandGroups, as REST and MCP query groups). Who
// may see the members is checked where it is known: recipient for recipients, the API for callers.
func (s *Service) expand(ctx context.Context, list ...sites.Site) ([]sites.Site, error) {
	out, _, err := sites.ExpandGroups(ctx, s.Groups, s.Sites, list, func(sites.Site) bool { return true })
	return out, err
}

// members are the ids of the sites behind site's numbers: a group's members, else site itself.
func (s *Service) members(ctx context.Context, site sites.Site) ([]uint32, error) {
	list, err := s.expand(ctx, site)
	ids := make([]uint32, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	return ids, err
}

// series returns the alert metric per period for every period of kind in [from, to), zero-filled, oldest first.
func (s *Service) series(ctx context.Context, site sites.Site, r AlertRule, from, to time.Time, loc *time.Location) ([]Window, []float64, error) {
	fs, err := Filters(s.Catalog, r.Filter)
	if err != nil {
		return nil, nil, err
	}
	ids, err := s.members(ctx, site)
	if err != nil {
		return nil, nil, err
	}
	f, t := days(from, to, loc)
	res, err := s.Runner.Run(ctx, scope(site.OrgID, ids...), semantic.Query{
		SiteIDs: ids, From: f, To: t, Timezone: loc.String(), Metrics: []string{r.Metric},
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
	// LastEventAt answers tracking_stopped previews, which have no points.
	LastEventAt *time.Time `json:"last_event_at,omitempty" doc:"tracking_stopped: the site's latest event; absent before the first event."`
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
	if r.Condition == NewErrorGroup { // ponytail: no simulation; it would take one error group query per period
		return Preview{Points: []Point{}}, nil
	}
	if r.Condition == TrackingStopped {
		a, ok, err := s.activity(ctx, site)
		if err != nil || !ok {
			return Preview{Points: []Point{}}, err
		}
		return Preview{Points: []Point{}, LastEventAt: &a.LastEventAt}, nil
	}
	last := lastComplete(r.Period, s.now(), loc)
	n := previewDays[r.Period]
	from := periodAt(r.Period, last.End.AddDate(0, 0, -n), loc)
	ws, vs, err := s.series(ctx, site, r, lookback(r, from, loc), last.End, loc)
	if err != nil {
		return Preview{}, err
	}
	vals, first, pp := byStart(ws, vs), s.firstEvent(ctx, r, site), percentMetric(s.Catalog, r.Metric)
	out := Preview{Points: []Point{}, Days: n}
	var h []bool
	for i, w := range ws {
		if w.Start.Before(from.Start) { // lookback only
			continue
		}
		out.Points = append(out.Points, Point{Start: w.Start, Value: vs[i]})
		h = append(h, judge(r, w, vals, first, loc, pp).holds)
	}
	for i, f := range fires(h) {
		out.Points[i].Holds, out.Points[i].Fired = h[i], f
		if f {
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
	if a.Condition == TrackingStopped {
		at := now.Truncate(stoppedEvery) // last_period marks the check, not a metric period
		if a.LastPeriod != nil && !at.After(*a.LastPeriod) {
			return false, nil
		}
		v, value, err := s.checkStopped(ctx, a.AlertRule, site, now)
		if err != nil {
			return false, err
		}
		return true, s.record(ctx, a, site, Window{Start: at, End: now}, v, value, loc, now)
	}
	cur := lastComplete(a.Period, now.Add(-settle), loc)
	if a.LastPeriod != nil && !cur.Start.After(*a.LastPeriod) {
		return false, nil
	}
	check := s.check
	if a.Condition == NewErrorGroup {
		check = func(ctx context.Context, _ AlertRule, site sites.Site, cur Window, _ *time.Location) (float64, verdict, error) {
			return s.newGroups(ctx, site, cur)
		}
	}
	x, v, err := check(ctx, a.AlertRule, site, cur, loc)
	if err != nil {
		return false, err
	}
	return true, s.record(ctx, a, site, cur, v, &x, loc, now)
}

// record stores the evaluation of period cur; a state change enqueues "fired" or "resolved" deliveries in the same
// transaction. Each condition notifies once when it starts to hold and once when it stops, never in between.
func (s *Service) record(ctx context.Context, a Alert, site sites.Site, cur Window, v verdict, value *float64, loc *time.Location, now time.Time) error {
	e := AlertEvaluation{OrgID: a.OrgID, ID: a.ID, State: a.State, Value: value, Period: cur.Start, LastFiredAt: a.LastFiredAt}
	var event string
	switch {
	case a.Condition == NewErrorGroup: // every period with new groups notifies; there is nothing to resolve
		e.State = StateOK
		if v.holds {
			e.State, e.LastFiredAt, event = StateFiring, &now, EventFired
		}
	case v.holds && a.State != StateFiring:
		e.State, e.LastFiredAt, event = StateFiring, &now, EventFired
	case !v.holds && a.State == StateFiring:
		e.State, event = StateOK, EventResolved
	}
	var ds []Delivery
	if event != "" {
		var x float64
		if value != nil {
			x = *value
		}
		notice := func(lang string) notice { return s.alertNotice(ctx, a, site, event, cur, x, v, loc, lang) }
		var err error
		if ds, err = s.alertDeliveries(ctx, a, site, event, notice, now); err != nil {
			return err
		}
	}
	return s.Store.RecordAlert(ctx, e, ds)
}

// settle is how long after a period ends it is evaluated: late events (ingest batches, retries) land first.
// ponytail: fixed; make it configurable if a deployment's ingest lag is larger.
const settle = 10 * time.Minute

// stoppedEvery is how often a tracking_stopped alert is checked (the job runs every minute; activity is cached).
const stoppedEvery = 5 * time.Minute
