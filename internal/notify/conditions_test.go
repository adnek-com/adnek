package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestExpected(t *testing.T) {
	for _, c := range []struct {
		name         string
		base         []float64
		k, minChange float64
		ok           bool
		want         Band
		normal, odd  []float64
	}{
		{name: "too short", base: []float64{100, 100, 100}, k: 3, minChange: 10},
		// A flat series has MAD 0: the minimum change alone sets the width.
		{name: "flat", base: []float64{100, 100, 100, 100, 100, 100}, k: 3, minChange: 10, ok: true,
			want: Band{100, 90, 110}, normal: []float64{90, 100, 110}, odd: []float64{89, 111, 0}},
		// Median 100, deviations 2,2,5,5,10,10 -> MAD 5 -> width 3 × 1.4826 × 5 = 22.239.
		{name: "noisy", base: []float64{90, 95, 98, 102, 105, 110}, k: 3, minChange: 1, ok: true,
			want: Band{100, 77.761, 122.239}, normal: []float64{78, 122}, odd: []float64{77, 123}},
		// One outage week does not move the median.
		{name: "outlier", base: []float64{100, 0, 100, 104, 96, 100, 98, 102}, k: 3, minChange: 5, ok: true,
			want: Band{100, 91.1044, 108.8956}, normal: []float64{92, 108}, odd: []float64{90, 0}},
		// Tiny counts: the scaled MAD would flag 5 visits; the minimum change keeps them normal.
		{name: "tiny", base: []float64{1, 0, 2, 1, 0, 1}, k: 3, minChange: 10, ok: true,
			want: Band{1, 0, 11}, normal: []float64{0, 5, 11}, odd: []float64{12}},
		{name: "tiny without floor", base: []float64{1, 0, 2, 1, 0, 1}, k: 3, minChange: 0.1, ok: true,
			want: Band{1, 0, 3.2239}, normal: []float64{3}, odd: []float64{5}},
		{name: "higher k is calmer", base: []float64{90, 95, 98, 102, 105, 110}, k: 6, minChange: 1, ok: true,
			want: Band{100, 55.522, 144.478}, normal: []float64{60, 140}, odd: []float64{150}},
	} {
		b, ok := expected(c.base, c.k, c.minChange)
		if ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
			continue
		}
		if !ok {
			continue
		}
		if !near(b.Typical, c.want.Typical) || !near(b.Low, c.want.Low) || !near(b.High, c.want.High) {
			t.Errorf("%s: band %+v, want %+v", c.name, b, c.want)
		}
		for _, x := range c.normal {
			if b.outside(x) {
				t.Errorf("%s: %v flagged", c.name, x)
			}
		}
		for _, x := range c.odd {
			if !b.outside(x) {
				t.Errorf("%s: %v not flagged", c.name, x)
			}
		}
	}
}

func near(a, b float64) bool { return a-b < 1e-3 && b-a < 1e-3 }

// A seasonal series: weekdays ~1000 visits, weekends ~300. The baseline is the same weekday, so a quiet Saturday
// is normal while the same number on a Wednesday is unusual; weeks before the first event never count.
func TestJudgeSeasonal(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	day := func(d int) Window { return periodAt(PeriodDay, time.Date(2026, 12, d, 12, 0, 0, 0, berlin), berlin) }
	vals := map[int64]float64{}
	start := time.Date(2026, 10, 1, 12, 0, 0, 0, berlin)
	for d := start; d.Before(time.Date(2026, 12, 14, 0, 0, 0, 0, berlin)); d = d.AddDate(0, 0, 1) {
		v := 1000.0 + float64(d.Day()%5)*10
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			v = 300 + float64(d.Day()%3)*10
		}
		vals[periodAt(PeriodDay, d, berlin).Start.Unix()] = v
	}
	r := AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 3, MinChange: 50}
	sat, wed := day(12), day(9) // Saturday, Wednesday
	if v := judge(r, sat, withValue(vals, sat, 310), time.Time{}, berlin, false); v.holds || v.band == nil || v.band.Typical > 400 {
		t.Errorf("quiet Saturday: %+v %+v", v, v.band)
	}
	v := judge(r, wed, withValue(vals, wed, 310), time.Time{}, berlin, false)
	if !v.holds || v.band.Low < 900 {
		t.Errorf("quiet Wednesday: %+v %+v", v, v.band)
	}
	if v := judge(r, wed, withValue(vals, wed, 1500), time.Time{}, berlin, false); !v.holds {
		t.Error("busy Wednesday not flagged")
	}
	// Four weeks is the least history: with the first event three weeks back there is no verdict.
	if v := judge(r, wed, withValue(vals, wed, 310), day(9).Start.AddDate(0, 0, -21), berlin, false); v.holds || v.band != nil {
		t.Errorf("short history: %+v", v)
	}
	r.BaselineWeeks = 4
	if got := lookback(r, wed, berlin); !got.Equal(wed.Start.AddDate(0, 0, -28)) {
		t.Errorf("lookback %v", got)
	}
	// Hourly rules compare the same hour of the same weekday (DST-safe wall clock).
	h := periodAt(PeriodHour, time.Date(2026, 4, 1, 9, 0, 0, 0, berlin), berlin)
	hr := AlertRule{Period: PeriodHour, Condition: Unusual, BaselineWeeks: 4}
	if ws := baselineWindows(hr, h, berlin); ws[0].Start.In(berlin).Hour() != 9 || ws[3].Start.In(berlin).Format("2006-01-02 15") != "2026-03-04 09" {
		t.Errorf("hourly baseline %v", ws)
	}
}

func withValue(m map[int64]float64, w Window, v float64) map[int64]float64 {
	out := map[int64]float64{}
	for k, x := range m {
		out[k] = x
	}
	out[w.Start.Unix()] = v
	return out
}

// recordingStore keeps one alert's evaluations and deliveries (RecordAlert); channels are not used.
type recordingStore struct {
	Store
	evals []AlertEvaluation
	ds    [][]Delivery
}

func (r *recordingStore) RecordAlert(_ context.Context, e AlertEvaluation, ds []Delivery) error {
	r.evals = append(r.evals, e)
	r.ds = append(r.ds, ds)
	return nil
}

// Tracking stopped: one message when events stop, none while they stay away, one when they resume.
func TestTrackingStoppedTransitions(t *testing.T) {
	site := sites.Site{ID: 3, OrgID: 1, Name: "App", Timezone: "UTC"}
	var last *time.Time
	calls := 0
	store := &recordingStore{}
	s := &Service{Store: store, Users: fakeMembers{}, Sites: fakeMembers{}, Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example",
		Activity: func(_ context.Context, orgID uint32, _ ...uint32) (map[uint32]sites.Activity, error) {
			calls++
			if last == nil {
				return map[uint32]sites.Activity{}, nil
			}
			return map[uint32]sites.Activity{site.ID: {FirstEventAt: last.AddDate(0, -1, 0), LastEventAt: *last}}, nil
		}}
	a := Alert{ID: 7, OrgID: 1, SiteID: 3, Name: "App silent", State: StateOK, Channels: Targets{MemberIDs: []int64{1}},
		AlertRule: AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 6}}
	t0 := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	step := func(now time.Time, wantEval bool, wantEvent string) {
		t.Helper()
		n := len(store.evals)
		ok, err := s.evaluateAlert(t.Context(), a, site, now)
		if err != nil || ok != wantEval || (len(store.evals) > n) != wantEval {
			t.Fatalf("%v: evaluated %v err %v", now, ok, err)
		}
		if !ok {
			return
		}
		e, ds := store.evals[n], store.ds[n]
		a.State, a.LastPeriod, a.LastFiredAt, a.LastValue = e.State, &e.Period, e.LastFiredAt, e.Value
		if (wantEvent == "") != (len(ds) == 0) || (wantEvent != "" && ds[0].Event != wantEvent) {
			t.Fatalf("%v: deliveries %+v, want %q", now, ds, wantEvent)
		}
	}

	step(t0, true, "") // no event yet: never fires before tracking started
	if a.LastValue != nil {
		t.Errorf("value before the first event: %v", *a.LastValue)
	}
	step(t0.Add(2*time.Minute), false, "") // same 5-minute slot
	ev := t0.Add(10 * time.Minute)
	last = &ev
	step(t0.Add(15*time.Minute), true, "")             // events arrive
	step(ev.Add(5*time.Hour+55*time.Minute), true, "") // 5 h 55 min: not yet
	step(ev.Add(6*time.Hour), true, EventFired)        // 6 h: stopped
	step(ev.Add(9*time.Hour), true, "")                // still stopped: no repeat
	step(ev.Add(30*time.Hour), true, "")               // a day later: still no repeat
	if a.State != StateFiring || *a.LastValue != 30 {
		t.Errorf("while stopped: %s %v", a.State, *a.LastValue)
	}
	back := ev.Add(30*time.Hour + 2*time.Minute)
	last = &back
	step(ev.Add(30*time.Hour+5*time.Minute), true, EventResolved) // resumed
	step(ev.Add(30*time.Hour+10*time.Minute), true, "")
	if a.State != StateOK {
		t.Errorf("after resume: %s", a.State)
	}

	var fired, resumed email
	for _, ds := range store.ds {
		if len(ds) > 0 && ds[0].Event == EventFired {
			_ = json.Unmarshal(ds[0].Payload, &fired)
		}
		if len(ds) > 0 && ds[0].Event == EventResolved {
			_ = json.Unmarshal(ds[0].Payload, &resumed)
		}
	}
	if fired.Subject != "Tracking stopped on App" || !strings.Contains(fired.Text, "Last event, 13 Dec 2026, 08:10 UTC: 6 h 0 min ago") ||
		!strings.Contains(fired.Text, "Alert after 6 h") || !strings.Contains(fired.Text, "No events have arrived for 6 h") {
		t.Errorf("stopped email %q\n%s", fired.Subject, fired.Text)
	}
	if resumed.Subject != "Tracking resumed on App" || !strings.Contains(resumed.Text, "Events are arriving again") {
		t.Errorf("resumed email %q\n%s", resumed.Subject, resumed.Text)
	}
	if strings.Contains(fired.HTML, "Previous") || strings.Contains(fired.Text, "Previous") {
		t.Error("tracking email shows a previous period")
	}
}

func TestUnusualNotice(t *testing.T) {
	site := sites.Site{ID: 3, OrgID: 1, Name: "Shop", Domain: "shop.example", Currency: "EUR"}
	a := Alert{ID: 9, OrgID: 1, SiteID: 3, Name: "Odd traffic", AlertRule: AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 3, MinChange: 10}}
	s := &Service{Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example"}
	w := Window{time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	v := verdict{holds: true, band: &Band{Typical: 1000, Low: 820, High: 1180}}
	n := s.alertNotice(t.Context(), a, site, EventFired, w, 412, v, time.UTC, i18n.EN)
	m, err := n.email()
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Alert: Visits unusual for this weekday on Shop" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{"412", "Expected 820 – 1,180", "Typical: 1,000", "▼ 59 %",
		"same weekday in the last 6 weeks"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("text lacks %q:\n%s", want, m.Text)
		}
	}
	if !strings.Contains(m.HTML, "Expected 820 – 1,180") {
		t.Error("HTML lacks the expected range")
	}
	var p WebhookPayload
	if err := json.Unmarshal(n.webhook(time.Now()), &p); err != nil || p.Expected == nil || p.Expected.High != 1180 || p.Alert.BaselineWeeks != 6 || p.Value != 412 {
		t.Errorf("webhook %+v %v", p, err)
	}
	de := s.alertNotice(t.Context(), a, site, EventFired, w, 412, v, time.UTC, i18n.DE)
	if de.Limit != "Erwartet 820–1.180" || de.PrevLabel != "Üblich" {
		t.Errorf("German %q %q", de.Limit, de.PrevLabel)
	}
	for _, k := range unusualKeys {
		if i18n.T("de", k) == k {
			t.Errorf("no German for rule %q", k)
		}
	}
}

func TestValidateConditions(t *testing.T) {
	cat := semantic.DefaultCatalog()
	for name, c := range map[string]struct {
		r  AlertRule
		ok bool
	}{
		"stopped":            {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 6}, true},
		"stopped 72":         {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 72}, true},
		"stopped 0":          {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 0}, false},
		"stopped 73":         {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 73}, false},
		"stopped fraction":   {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 1.5}, false},
		"stopped filter":     {AlertRule{Metric: "visits", Period: PeriodHour, Condition: TrackingStopped, Threshold: 6, Filter: "country==DE"}, false},
		"unusual":            {AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 3, MinChange: 10}, true},
		"unusual weeks":      {AlertRule{Metric: "bounce_rate", Period: PeriodHour, Condition: Unusual, Threshold: 3, MinChange: 5, BaselineWeeks: 8}, true},
		"unusual 3 weeks":    {AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 3, MinChange: 10, BaselineWeeks: 3}, false},
		"unusual no floor":   {AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 3}, false},
		"unusual k 0":        {AlertRule{Metric: "visits", Period: PeriodDay, Condition: Unusual, Threshold: 0, MinChange: 10}, false},
		"unusual bad metric": {AlertRule{Metric: "nope", Period: PeriodDay, Condition: Unusual, Threshold: 3, MinChange: 10}, false},
	} {
		err := ValidateRule(cat, c.r)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrInvalid)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	l := labels{cat: cat, lang: i18n.EN}
	if got := ruleText(l, AlertRule{Condition: TrackingStopped, Threshold: 6}, ""); got != "No events for 6 hours" {
		t.Errorf("rule %q", got)
	}
	if got := ruleText(l, AlertRule{Metric: "visits", Period: PeriodHour, Condition: Unusual}, ""); got != "Visits unusual for this hour of the week" {
		t.Errorf("rule %q", got)
	}
}
