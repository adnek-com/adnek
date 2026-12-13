// Package fx converts amounts between currencies with the euro foreign exchange reference rates of the European
// Central Bank (ECB): an embedded copy of the last 90 days (data/, `make fx`) is the fallback, the daily rates that
// Job stores in Postgres complete it. A conversion uses the rate of the amount's UTC day, or the last one published
// before it (weekends, holidays); a day older than every known rate uses the oldest one.
package fx

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed data/eurofxref-hist-90d.xml
var embeddedXML []byte

// Days maps a UTC day to that day's euro rates: units of the currency per 1 EUR (EUR itself is implicit).
type Days = map[time.Time]map[string]float64

var codeRe = regexp.MustCompile(`^[A-Z]{3}$`)

// Parse reads an ECB reference rate document (eurofxref-daily.xml or eurofxref-hist*.xml). It fails on a document
// without any day, and on a malformed day, currency or rate.
func Parse(r io.Reader) (Days, error) {
	var doc struct {
		Days []struct {
			Time  string `xml:"time,attr"`
			Rates []struct {
				Currency string `xml:"currency,attr"`
				Rate     string `xml:"rate,attr"`
			} `xml:"Cube"`
		} `xml:"Cube>Cube"`
	}
	if err := xml.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("fx: parse: %w", err)
	}
	out := Days{}
	for _, d := range doc.Days {
		day, err := time.Parse(time.DateOnly, d.Time)
		if err != nil {
			return nil, fmt.Errorf("fx: parse: day %q: %w", d.Time, err)
		}
		rates := map[string]float64{}
		for _, c := range d.Rates {
			var v float64
			if _, err := fmt.Sscan(c.Rate, &v); err != nil || !codeRe.MatchString(c.Currency) || !(v > 0) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("fx: parse: %s: bad rate %q for %q", d.Time, c.Rate, c.Currency)
			}
			rates[c.Currency] = v
		}
		if len(rates) > 0 {
			out[day] = rates
		}
	}
	if len(out) == 0 {
		return nil, errors.New("fx: parse: no rates in the document")
	}
	return out, nil
}

// point is one published rate of a currency.
type point struct {
	day  time.Time
	rate float64
}

// Table is an immutable set of daily euro rates.
type Table struct {
	rates  map[string][]point // per currency, ascending by day
	latest time.Time          // newest day of any currency
}

// NewTable merges sets of daily rates; a later set wins for the same day and currency.
func NewTable(sets ...Days) *Table {
	merged := Days{}
	for _, s := range sets {
		for day, rates := range s {
			day = day.UTC().Truncate(24 * time.Hour)
			m := merged[day]
			if m == nil {
				m = map[string]float64{}
				merged[day] = m
			}
			for c, v := range rates {
				m[c] = v
			}
		}
	}
	t := &Table{rates: map[string][]point{}}
	for day, rates := range merged {
		for c, v := range rates {
			t.rates[c] = append(t.rates[c], point{day, v})
		}
		if day.After(t.latest) {
			t.latest = day
		}
	}
	for _, ps := range t.rates {
		slices.SortFunc(ps, func(a, b point) int { return a.day.Compare(b.day) })
	}
	return t
}

// euro returns the rate of code per EUR on day: the last one published on or before it, else the oldest known.
func (t *Table) euro(code string, day time.Time) (float64, bool) {
	if code == "EUR" {
		return 1, true
	}
	ps := t.rates[code]
	if len(ps) == 0 {
		return 0, false
	}
	day = day.UTC().Truncate(24 * time.Hour)
	// The first point after day; the one before it is the rate of day.
	i, _ := slices.BinarySearchFunc(ps, day, func(p point, d time.Time) int {
		if p.day.After(d) {
			return 1
		}
		return -1
	})
	if i == 0 {
		return ps[0].rate, true
	}
	return ps[i-1].rate, true
}

// Rate returns the factor that converts an amount in from to to on day (amount in to = amount in from × rate),
// crossing over the euro. ok is false when either currency has no rate.
func (t *Table) Rate(from, to string, day time.Time) (rate float64, ok bool) {
	if from == to {
		return 1, true
	}
	f, ok1 := t.euro(from, day)
	g, ok2 := t.euro(to, day)
	if !ok1 || !ok2 {
		return 0, false
	}
	return g / f, true
}

// Has reports whether code has a rate (EUR always has).
func (t *Table) Has(code string) bool { return code == "EUR" || len(t.rates[code]) > 0 }

// Latest returns the newest day of the table.
func (t *Table) Latest() time.Time { return t.latest }

// Convert returns amount × rate rounded half away from zero to 4 decimals, the scale of the Decimal(18, 4)
// revenue columns.
func Convert(amount, rate float64) float64 { return math.Round(amount*rate*1e4) / 1e4 }

// embedded returns the embedded rates (parsed once).
var embedded = sync.OnceValue(func() Days {
	days, err := Parse(bytes.NewReader(embeddedXML))
	if err != nil {
		panic(err) // the embedded file is checked by the tests
	}
	return days
})

// Embedded returns the table of the embedded rates.
var Embedded = sync.OnceValue(func() *Table { return NewTable(embedded()) })

// Supported reports whether amounts in code can be converted: the currency has an ECB reference rate (or is EUR).
// The embedded table decides, so the collector answers the same with or without the database.
func Supported(code string) bool { return Embedded().Has(code) }

// Rates is the current table, read by the ingest worker and replaced by Job. Use NewRates.
type Rates struct{ t atomic.Pointer[Table] }

// NewRates returns Rates holding the embedded table.
func NewRates() *Rates {
	r := &Rates{}
	r.t.Store(Embedded())
	return r
}

// Rate is Table.Rate on the current table.
func (r *Rates) Rate(from, to string, day time.Time) (float64, bool) {
	return r.t.Load().Rate(from, to, day)
}

// set replaces the table by the embedded rates completed by stored (stored wins for the same day).
func (r *Rates) set(stored Days) { r.t.Store(NewTable(embedded(), stored)) }
