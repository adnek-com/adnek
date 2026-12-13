package notify

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// labels names metrics and dimensions for messages in one language (internal/i18n): the catalog, plus the org's
// goals for goal metrics.
type labels struct {
	cat   *semantic.Catalog
	goals map[int64]string
	lang  string // i18n.EN or i18n.DE
}

func (s *Service) labels(ctx context.Context, orgID uint32, lang string) labels {
	l := labels{cat: s.Catalog, goals: map[int64]string{}, lang: i18n.Lang(lang)}
	if s.Goals != nil {
		if gs, err := s.Goals.ListGoalsByOrg(ctx, orgID); err == nil {
			for _, g := range gs {
				l.goals[g.ID] = g.Name
			}
		}
	}
	return l
}

// t is i18n.T in the labels' language.
func (l labels) t(key string, args ...any) string { return i18n.T(l.lang, key, args...) }

// metric returns the display name, unit and good direction of a metric id.
func (l labels) metric(id string) (name, unit, good string) {
	for _, m := range l.cat.Metrics() {
		if m.ID == id {
			return l.t(m.Name), m.Unit, m.GoodDirection
		}
	}
	if rest, ok := strings.CutPrefix(id, "goal:"); ok {
		num, kind, _ := strings.Cut(rest, ":")
		n, _ := strconv.ParseInt(num, 10, 64)
		g := l.goals[n]
		if g == "" {
			g = l.t("Goal %s", num)
		}
		switch kind {
		case "conversion_rate":
			return l.t("%s · conversion rate", g), semantic.UnitPercent, semantic.GoodUp
		case "revenue":
			return l.t("%s · revenue", g), "currency", semantic.GoodUp
		}
		return l.t("%s · conversions", g), semantic.UnitCount, semantic.GoodUp
	}
	if id == "revenue" {
		return l.t("Revenue"), "currency", semantic.GoodUp
	}
	return id, semantic.UnitCount, semantic.GoodNeutral
}

// dimension returns a dimension's display name.
func (l labels) dimension(id string) string {
	if d, ok := dimension(l.cat, id); ok {
		return l.t(d.Name)
	}
	return id
}

// formatValue formats a metric value for people in lang (its separators, the unit as a suffix).
func formatValue(lang string, v float64, unit, currency string) string {
	switch unit {
	case semantic.UnitPercent:
		return i18n.Number(lang, v, 1) + " %"
	case semantic.UnitSeconds:
		s := int64(math.Round(v))
		if s < 60 {
			return i18n.T(lang, "%d s", s)
		}
		if s < 3600 {
			return i18n.T(lang, "%d min %d s", s/60, s%60)
		}
		return i18n.T(lang, "%d h %d min", s/3600, s%3600/60)
	case semantic.UnitRatio:
		return i18n.Number(lang, v, 2)
	case "currency":
		return i18n.Number(lang, v, 2) + " " + currency
	}
	if v == math.Trunc(v) {
		return i18n.Number(lang, v, 0)
	}
	return i18n.Number(lang, v, 2)
}

// change describes cur vs prev per design-system §4.7: percent change, percentage points for percent metrics,
// "New" when prev is 0, "0 %" below 0.5 %. tone is good, bad or neutral by the metric's good direction.
func change(lang string, cur, prev float64, unit, good string) (text, tone string) {
	var d float64
	var suffix string
	pp := " " + i18n.T(lang, "pp")
	switch {
	case unit == semantic.UnitPercent:
		d, suffix = cur-prev, pp
	case prev == 0 && cur == 0:
		return "0 %", "neutral"
	case prev == 0:
		return i18n.T(lang, "New"), "neutral"
	default:
		d, suffix = (cur-prev)/prev*100, " %"
	}
	if math.Abs(d) < 0.5 && suffix == " %" || math.Abs(d) < 0.05 {
		return "0" + suffix, "neutral"
	}
	arrow, dir := "▲ ", semantic.GoodUp
	if d < 0 {
		arrow, dir = "▼ ", semantic.GoodDown
	}
	dec := 1
	if math.Abs(d) >= 10 && suffix == " %" {
		dec = 0
	}
	text = arrow + i18n.Number(lang, math.Abs(d), dec) + suffix
	if math.Abs(d) >= 1000 && suffix == " %" {
		text = arrow + ">999 %"
	}
	switch good {
	case dir:
		tone = "good"
	case semantic.GoodNeutral, "":
		tone = "neutral"
	default:
		tone = "bad"
	}
	return text, tone
}

// periodText names a period for people in loc: "Tue 9 Dec 2026", "9 Dec 2026, 14:00–15:00", "1 – 7 Dec 2026",
// "November 2026" (German: "Di., 09.12.2026", "01.–07.12.2026", "November 2026").
func periodText(lang, kind string, w Window, loc *time.Location) string {
	s := w.Start.In(loc)
	switch kind {
	case PeriodHour:
		return i18n.Date(lang, s, "2 Jan 2006, 15:04") + "–" + w.End.In(loc).Format("15:04") + " " + s.Format("MST")
	case PeriodWeek:
		return rangeText(lang, w, loc)
	case "month":
		return i18n.Date(lang, s, "January 2006")
	}
	return i18n.Date(lang, s, "Mon 2 Jan 2006")
}

// rangeText names a range of whole days: "Tue 9 Dec 2026", "1 – 30 Nov 2026", "28 Nov – 4 Dec 2026"
// (German: "Di., 09.12.2026", "01.–30.11.2026", "28.11.–04.12.2026").
func rangeText(lang string, w Window, loc *time.Location) string {
	s, e := w.Start.In(loc), w.End.Add(-time.Nanosecond).In(loc)
	switch {
	case s.Format(time.DateOnly) == e.Format(time.DateOnly):
		return i18n.Date(lang, s, "Mon 2 Jan 2006")
	case s.Year() != e.Year():
		return i18n.Date(lang, s, "2 Jan 2006") + " – " + i18n.Date(lang, e, "2 Jan 2006")
	case s.Month() != e.Month():
		return i18n.Date(lang, s, "2 Jan|range start") + i18n.T(lang, " – ") + i18n.Date(lang, e, "2 Jan 2006")
	}
	return i18n.Date(lang, s, "2|range start") + i18n.T(lang, " – ") + i18n.Date(lang, e, "2 Jan 2006")
}

// ruleKeys are the alert rule sentences per period: above, below, up, down.
var ruleKeys = map[string][4]string{
	PeriodHour: {"%s above %s per hour", "%s below %s per hour", "%s up %s vs previous hour", "%s down %s vs previous hour"},
	PeriodDay:  {"%s above %s per day", "%s below %s per day", "%s up %s vs previous day", "%s down %s vs previous day"},
	PeriodWeek: {"%s above %s per week", "%s below %s per week", "%s up %s vs previous week", "%s down %s vs previous week"},
}

// unusualKeys are the unusual-change rule sentences per period.
var unusualKeys = map[string]string{
	PeriodHour: "%s unusual for this hour of the week",
	PeriodDay:  "%s unusual for this weekday",
	PeriodWeek: "%s unusual compared with recent weeks",
}

// ruleText is an alert rule in words: "Visits below 100 per day", "Bounce rate up 5 pp vs previous week".
func ruleText(l labels, r AlertRule, currency string) string {
	name, unit, _ := l.metric(r.Metric)
	keys, ok := ruleKeys[r.Period]
	if !ok {
		keys = ruleKeys[PeriodDay]
	}
	switch r.Condition {
	case NewErrorGroup:
		return l.t("New or regressed error groups")
	case TrackingStopped:
		if r.Threshold == 1 {
			return l.t("No events for 1 hour")
		}
		return l.t("No events for %d hours", int(r.Threshold))
	case Unusual:
		return l.t(unusualKeys[r.Period], name)
	case Above:
		return l.t(keys[0], name, formatValue(l.lang, r.Threshold, unit, currency))
	case Below:
		return l.t(keys[1], name, formatValue(l.lang, r.Threshold, unit, currency))
	}
	amount := i18n.Number(l.lang, r.Threshold, -1) + " %"
	if unit == semantic.UnitPercent {
		amount = i18n.Number(l.lang, r.Threshold, -1) + " " + l.t("pp")
	}
	if r.Condition == ChangePctDown {
		return l.t(keys[3], name, amount)
	}
	return l.t(keys[2], name, amount)
}

// siteURL links to a site's report for a period and filter (the web UI's URL state, design-system §5.5).
func (s *Service) siteURL(site sites.Site, w Window, loc *time.Location, filter string) string {
	f, t := days(w.Start, w.End, loc)
	u := fmt.Sprintf("%s/sites/%d?from=%s&to=%s", strings.TrimRight(s.BaseURL, "/"), site.ID, f, t)
	if filter != "" {
		u += "&f=" + url.QueryEscape(filter)
	}
	return u
}
