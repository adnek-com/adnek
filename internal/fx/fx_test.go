package fx

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func day(s string) time.Time { t, _ := time.Parse(time.DateOnly, s); return t }

const twoDays = `<?xml version="1.0" encoding="UTF-8"?>
<gesmes:Envelope xmlns:gesmes="http://www.gesmes.org/xml/2002-08-01" xmlns="http://www.ecb.int/vocabulary/2002-08-01/eurofxref">
<gesmes:subject>Reference rates</gesmes:subject>
<Cube>
  <Cube time='2026-12-11'><Cube currency='USD' rate='1.0820'/><Cube currency='GBP' rate='0.83505'/><Cube currency='JPY' rate='174.42'/></Cube>
  <Cube time='2026-12-10'><Cube currency='USD' rate='1.0855'/><Cube currency='GBP' rate='0.83418'/></Cube>
</Cube>
</gesmes:Envelope>`

func table(t *testing.T) *Table {
	t.Helper()
	days, err := Parse(strings.NewReader(twoDays))
	if err != nil {
		t.Fatal(err)
	}
	return NewTable(days)
}

func TestParse(t *testing.T) {
	days, err := Parse(strings.NewReader(twoDays))
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 2 || days[day("2026-12-11")]["USD"] != 1.082 || days[day("2026-12-10")]["GBP"] != 0.83418 {
		t.Fatalf("days = %v", days)
	}
	for name, doc := range map[string]string{
		"empty":     `<Envelope><Cube></Cube></Envelope>`,
		"bad rate":  `<Envelope><Cube><Cube time="2026-12-11"><Cube currency="USD" rate="x"/></Cube></Cube></Envelope>`,
		"zero rate": `<Envelope><Cube><Cube time="2026-12-11"><Cube currency="USD" rate="0"/></Cube></Cube></Envelope>`,
		"bad code":  `<Envelope><Cube><Cube time="2026-12-11"><Cube currency="usd" rate="1"/></Cube></Cube></Envelope>`,
		"bad day":   `<Envelope><Cube><Cube time="11.12.2026"><Cube currency="USD" rate="1"/></Cube></Cube></Envelope>`,
		"not xml":   `{"rates":{}}`,
	} {
		if _, err := Parse(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestEmbedded(t *testing.T) {
	tab := Embedded()
	for _, c := range []string{"EUR", "USD", "GBP", "CHF", "JPY", "SEK", "AUD"} {
		if !tab.Has(c) || !Supported(c) {
			t.Errorf("embedded table has no %s", c)
		}
	}
	if Supported("ARS") || Supported("XXX") {
		t.Error("ARS and XXX have no ECB reference rate")
	}
	if tab.Latest().IsZero() {
		t.Error("no latest day")
	}
}

func TestRate(t *testing.T) {
	tab := table(t)
	cases := []struct {
		name, from, to, day string
		want                float64
		ok                  bool
	}{
		{"same currency", "USD", "USD", "2026-12-11", 1, true},
		{"to euro", "USD", "EUR", "2026-12-11", 1 / 1.082, true},
		{"from euro", "EUR", "GBP", "2026-12-11", 0.83505, true},
		{"cross over the euro", "USD", "GBP", "2026-12-10", 0.83418 / 1.0855, true},
		// Saturday and Sunday use Friday's rate.
		{"weekend", "USD", "EUR", "2026-12-12", 1 / 1.082, true},
		{"sunday", "USD", "EUR", "2026-12-13", 1 / 1.082, true},
		// Before the first known day: the oldest rate.
		{"older than every rate", "USD", "EUR", "2020-01-01", 1 / 1.0855, true},
		// JPY appears only on the 11th: the 10th falls back to it too.
		{"currency missing that day", "JPY", "EUR", "2026-12-10", 1 / 174.42, true},
		{"missing currency", "ARS", "EUR", "2026-12-11", 0, false},
		{"missing target", "USD", "ARS", "2026-12-11", 0, false},
	}
	for _, c := range cases {
		got, ok := tab.Rate(c.from, c.to, day(c.day).Add(13*time.Hour))
		if ok != c.ok || math.Abs(got-c.want) > 1e-12 {
			t.Errorf("%s: Rate(%s, %s, %s) = %v, %v; want %v, %v", c.name, c.from, c.to, c.day, got, ok, c.want, c.ok)
		}
	}
}

func TestConvert(t *testing.T) {
	tab := table(t)
	rate, _ := tab.Rate("USD", "EUR", day("2026-12-11"))
	for _, c := range []struct{ amount, rate, want float64 }{
		{100, rate, 92.4214}, // 92.42144177…
		{19.99, rate, 18.4750},
		{0, rate, 0},
		{-20, rate, -18.4843}, // refunds round away from zero like the payment
		{1.00005, 1, 1.0001},  // half up at the fifth decimal
		{-1.00005, 1, -1.0001},
		{1e12, 1, 1e12},
	} {
		if got := Convert(c.amount, c.rate); got != c.want {
			t.Errorf("Convert(%v, %v) = %v, want %v", c.amount, c.rate, got, c.want)
		}
	}
}

func TestPublished(t *testing.T) {
	for now, want := range map[string]string{
		"2026-12-11T16:00:00Z": "2026-12-11", // Friday after the publication
		"2026-12-11T09:00:00Z": "2026-12-10", // Friday morning: Thursday's
		"2026-12-12T12:00:00Z": "2026-12-11", // Saturday: Friday's
		"2026-12-14T08:00:00Z": "2026-12-11", // Monday morning: Friday's
	} {
		n, _ := time.Parse(time.RFC3339, now)
		if got := Published(n); !got.Equal(day(want)) {
			t.Errorf("Published(%s) = %s, want %s", now, got.Format(time.DateOnly), want)
		}
	}
}

type memStore struct {
	days   Days
	locked bool
	saves  int
}

func (m *memStore) TryAdvisoryLock(context.Context, int64) (func(), bool, error) {
	if m.locked {
		return nil, false, nil
	}
	return func() {}, true, nil
}
func (m *memStore) FXRates(context.Context) (map[time.Time]map[string]float64, error) {
	out := Days{}
	for d, r := range m.days {
		out[d] = r
	}
	return out, nil
}
func (m *memStore) SaveFXRates(_ context.Context, days map[time.Time]map[string]float64) error {
	m.saves++
	if m.days == nil {
		m.days = Days{}
	}
	for d, r := range days {
		m.days[d] = r
	}
	return nil
}

func TestJob(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte(`<Envelope><Cube><Cube time="2030-01-04"><Cube currency="USD" rate="2"/></Cube></Cube></Envelope>`))
	}))
	defer srv.Close()
	st := &memStore{}
	rates := NewRates()
	j := &Job{Store: st, HTTP: srv.Client(), URL: srv.URL, Rates: rates,
		Now: func() time.Time { return time.Date(2030, 1, 4, 17, 0, 0, 0, time.UTC) }}
	if err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits != 1 || st.saves != 1 {
		t.Fatalf("hits %d, saves %d", hits, st.saves)
	}
	if r, _ := rates.Rate("USD", "EUR", day("2030-01-05")); r != 0.5 {
		t.Fatalf("rate after refresh = %v, want 0.5", r)
	}
	// Up to date: no second download; the stored day survives a reload.
	if err := j.RunOnce(context.Background()); err != nil || hits != 1 {
		t.Fatalf("second run: err %v, hits %d", err, hits)
	}
	if r, _ := rates.Rate("USD", "EUR", day("2030-01-05")); r != 0.5 {
		t.Fatalf("rate after reload = %v", r)
	}
	// Embedded days stay available next to the stored one.
	if r, ok := rates.Rate("USD", "EUR", Embedded().Latest()); !ok || r == 0.5 {
		t.Fatalf("embedded rate = %v, %v", r, ok)
	}

	// Another pod holds the lock, or no URL: no download, the table still loads.
	j.Now = func() time.Time { return time.Date(2030, 1, 9, 17, 0, 0, 0, time.UTC) }
	st.locked = true
	if err := j.RunOnce(context.Background()); err != nil || hits != 1 {
		t.Fatalf("locked: err %v, hits %d", err, hits)
	}
	st.locked, j.URL = false, ""
	if err := j.RunOnce(context.Background()); err != nil || hits != 1 {
		t.Fatalf("no URL: err %v, hits %d", err, hits)
	}
}

func TestJobRejectsBadDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("<", maxDocument+10)))
	}))
	defer srv.Close()
	st := &memStore{}
	j := &Job{Store: st, HTTP: srv.Client(), URL: srv.URL, Rates: NewRates()}
	if err := j.RunOnce(context.Background()); err == nil || st.saves != 0 {
		t.Fatalf("err %v, saves %d", err, st.saves)
	}
}
