package chart

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
)

// Field describes a result column: its display name, unit (semantic.Unit*) and which direction is better (up, down,
// neutral).
type Field struct{ Name, Unit, Good string }

// OtherLabel names the slice or series that sums the values beyond the largest ones.
const OtherLabel = "Other"

// maxParts is how many slices or pivoted series a chart shows, "Other" included.
const maxParts = 8

// FromResult turns a semantic query result into what a chart of kind shows; field describes each column id.
//   - line, area, bar, stacked bar: with a date column the dates are the x axis, else the dimension values; one
//     series per metric, or with a date column and dimensions one series per dimension value (the first metric; the
//     7 largest plus Other). A comparison (compare_from/compare_to) of a time series is drawn dashed.
//   - pie, donut: the first metric per dimension value (7 largest plus Other), or without dimensions one slice per
//     metric.
//   - table: every column, formatted.
//   - kpi: one tile per metric (totals, else the single row), with the change against the comparison if there is one.
func FromResult(res *semantic.Result, kind Kind, field func(id string) Field) Data {
	ti, dims, mets := -1, []int{}, []int{}
	for i, c := range res.Columns {
		switch c.Kind {
		case "time":
			ti = i
		case "dimension":
			dims = append(dims, i)
		default:
			mets = append(mets, i)
		}
	}
	name := func(i int) string {
		if i == ti {
			return "Date"
		}
		return field(res.Columns[i].ID).Name
	}
	unit := func(i int) string { return field(res.Columns[i].ID).Unit }
	dimLabel := func(row []any) string {
		parts := make([]string, 0, len(dims))
		for _, i := range dims {
			s := label(text(row[i]))
			if s == "" {
				s = "(none)"
			}
			parts = append(parts, s)
		}
		return strings.Join(parts, " · ")
	}
	var d Data
	switch kind {
	case Table:
		times := timeLabels(res.Rows, ti)
		for i := range res.Columns {
			d.Header = append(d.Header, name(i))
			d.Numeric = append(d.Numeric, res.Columns[i].Kind == "metric")
		}
		for r, row := range res.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				switch {
				case i == ti:
					cells[i] = times[r]
				case res.Columns[i].Kind == "metric":
					cells[i] = formatValue(value(v), unit(i), false)
				default:
					cells[i] = label(text(v))
				}
			}
			d.Rows = append(d.Rows, cells)
		}
		return d
	case KPI:
		for _, i := range mets {
			id := res.Columns[i].ID
			f := field(id)
			v := total(res.Totals, res.Rows, i, id, f.Unit)
			k := KPITile{Label: f.Name, Value: formatValue(v, f.Unit, false)}
			if c := res.Comparison; c != nil {
				k.Change, k.Tone = change(v, total(c.Totals, c.Rows, i, id, f.Unit), f.Good)
			}
			d.KPIs = append(d.KPIs, k)
		}
		return d
	case Pie, Donut:
		if len(mets) == 0 {
			return d
		}
		d.Unit = unit(mets[0])
		s := Series{Name: name(mets[0])}
		if len(dims) == 0 {
			for _, i := range mets {
				d.Categories = append(d.Categories, name(i))
				s.Values = append(s.Values, total(res.Totals, res.Rows, i, res.Columns[i].ID, unit(i)))
			}
		} else {
			for _, row := range res.Rows {
				d.Categories = append(d.Categories, dimLabel(row))
				s.Values = append(s.Values, value(row[mets[0]]))
			}
			d.Categories, s.Values = topN(d.Categories, s.Values)
		}
		d.Series = []Series{s}
		return d
	}
	if len(mets) == 0 {
		return d
	}
	d.Unit = unit(mets[0])
	switch {
	case ti >= 0 && len(dims) > 0: // pivot: one series per dimension value
		times := timeLabels(res.Rows, ti)
		pos := map[string]int{}
		for r := range res.Rows {
			if _, ok := pos[times[r]]; !ok {
				pos[times[r]] = len(d.Categories)
				d.Categories = append(d.Categories, times[r])
			}
		}
		byDim := map[string][]float64{}
		sums := map[string]float64{}
		var order []string
		for r, row := range res.Rows {
			k := dimLabel(row)
			if _, ok := byDim[k]; !ok {
				byDim[k] = nanSlice(len(d.Categories))
				order = append(order, k)
			}
			v := value(row[mets[0]])
			byDim[k][pos[times[r]]] = v
			if !math.IsNaN(v) {
				sums[k] += v
			}
		}
		sort.SliceStable(order, func(a, b int) bool { return sums[order[a]] > sums[order[b]] })
		for i, k := range order {
			if i == maxParts-1 && len(order) > maxParts {
				other := Series{Name: OtherLabel, Values: make([]float64, len(d.Categories)), Other: true}
				for _, k := range order[i:] {
					for j, v := range byDim[k] {
						if !math.IsNaN(v) {
							other.Values[j] += v
						}
					}
				}
				d.Series = append(d.Series, other)
				break
			}
			d.Series = append(d.Series, Series{Name: k, Values: byDim[k]})
		}
	case ti >= 0:
		d.Categories = timeLabels(res.Rows, ti)
		for _, i := range mets {
			d.Series = append(d.Series, column(res.Rows, i, name(i)))
		}
		if c := res.Comparison; c != nil && (kind == Line || kind == Area) {
			for _, i := range mets {
				s := column(c.Rows, i, name(i)+" (previous)")
				s.Compare = true
				s.Values = fit(s.Values, len(d.Categories)) // aligned by position
				d.Series = append(d.Series, s)
			}
		}
	case len(dims) > 0:
		for _, row := range res.Rows {
			d.Categories = append(d.Categories, dimLabel(row))
		}
		for _, i := range mets {
			d.Series = append(d.Series, column(res.Rows, i, name(i)))
		}
	default:
		d.Categories = []string{"Total"}
		for _, i := range mets {
			d.Series = append(d.Series, Series{Name: name(i), Values: []float64{total(res.Totals, res.Rows, i, res.Columns[i].ID, unit(i))}})
		}
	}
	return d
}

func nanSlice(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = math.NaN()
	}
	return out
}

func fit(v []float64, n int) []float64 {
	if len(v) >= n {
		return v[:n]
	}
	return append(v, nanSlice(n-len(v))...)
}

func column(rows [][]any, i int, name string) Series {
	s := Series{Name: name, Values: make([]float64, len(rows))}
	for r, row := range rows {
		s.Values[r] = value(row[i])
	}
	return s
}

// topN keeps the maxParts-1 largest values and sums the rest into Other.
func topN(cats []string, vals []float64) ([]string, []float64) {
	if len(vals) <= maxParts {
		return cats, vals
	}
	idx := make([]int, len(vals))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return nz(vals[idx[a]]) > nz(vals[idx[b]]) })
	var oc []string
	var ov []float64
	rest := 0.0
	for j, i := range idx {
		if j < maxParts-1 {
			oc, ov = append(oc, cats[i]), append(ov, vals[i])
		} else {
			rest += nz(vals[i])
		}
	}
	return append(oc, OtherLabel), append(ov, rest)
}

func nz(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	return v
}

// total is a metric's value over the whole result: its total, the single row, or the sum (counts, amounts) or mean
// (rates) of the rows.
func total(totals map[string]any, rows [][]any, i int, id, unit string) float64 {
	if v, ok := totals[id]; ok {
		return value(v)
	}
	if len(rows) == 1 {
		return value(rows[0][i])
	}
	sum, n := 0.0, 0
	for _, r := range rows {
		if v := value(r[i]); !math.IsNaN(v) {
			sum += v
			n++
		}
	}
	if n == 0 {
		return math.NaN()
	}
	if unit == semantic.UnitCount || unit == semantic.UnitCurrency || unit == "" {
		return sum
	}
	return sum / float64(n)
}

// change formats the relative change of v against prev and its tone (good is the metric's better direction).
func change(v, prev float64, good string) (string, int) {
	if math.IsNaN(v) || math.IsNaN(prev) || prev == 0 {
		return "", 0
	}
	pct := (v - prev) / math.Abs(prev) * 100
	s := fmt.Sprintf("%+.1f%% vs previous", pct)
	tone := 0
	switch {
	case pct > 0 && good == "up", pct < 0 && good == "down":
		tone = 1
	case pct < 0 && good == "up", pct > 0 && good == "down":
		tone = -1
	}
	return strings.Replace(s, "-", "−", 1), tone
}

// value converts a result cell to a number; NaN when it is none.
func value(v any) float64 {
	switch x := v.(type) {
	case nil:
		return math.NaN()
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return math.NaN()
		}
		return f
	case string:
		f, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return math.NaN()
		}
		return f
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(r.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(r.Uint())
	case reflect.Float32, reflect.Float64:
		return r.Float()
	case reflect.Pointer:
		if r.IsNil() {
			return math.NaN()
		}
		return value(r.Elem().Interface())
	}
	return math.NaN()
}

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// timeLabels formats the date column ti of rows as short labels: hours as "15:04" (with the day when the range
// spans several), days and weeks as "Jan 2", months as "Jan 2006".
func timeLabels(rows [][]any, ti int) []string {
	out := make([]string, len(rows))
	if ti < 0 {
		return out
	}
	ts := make([]time.Time, len(rows))
	ok := make([]bool, len(rows))
	hours, months, days := false, true, map[string]bool{}
	for r, row := range rows {
		ts[r], ok[r] = parseTime(row[ti])
		if !ok[r] {
			continue
		}
		hours = hours || ts[r].Hour() != 0 || ts[r].Minute() != 0
		months = months && ts[r].Day() == 1
		days[ts[r].Format(time.DateOnly)] = true
	}
	months = months && len(rows) > 1
	for r := range rows {
		switch {
		case !ok[r]:
			out[r] = label(text(rows[r][ti]))
		case hours && len(days) > 1:
			out[r] = ts[r].Format("Jan 2 15:04")
		case hours:
			out[r] = ts[r].Format("15:04")
		case months:
			out[r] = ts[r].Format("Jan 2006")
		default:
			out[r] = ts[r].Format("Jan 2")
		}
	}
	return out
}

func parseTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case time.Time:
		return x, true
	case *time.Time:
		if x != nil {
			return *x, true
		}
	case string:
		for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05", time.DateOnly} {
			if t, err := time.Parse(l, x); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

// formatValue formats v in unit (semantic units); compact shortens large counts for axis labels (12.3K).
func formatValue(v float64, unit string, compact bool) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "–"
	}
	switch unit {
	case semantic.UnitPercent:
		return trim(strconv.FormatFloat(v, 'f', 1, 64)) + "%"
	case semantic.UnitRatio:
		return trim(strconv.FormatFloat(v, 'f', 2, 64))
	case semantic.UnitSeconds:
		return duration(v)
	case semantic.UnitMilliseconds:
		if math.Abs(v) >= 1000 {
			return trim(strconv.FormatFloat(v/1000, 'f', 2, 64)) + " s"
		}
		return strconv.FormatFloat(math.Round(v), 'f', 0, 64) + " ms"
	case semantic.UnitCurrency:
		if compact && math.Abs(v) >= 10000 {
			return short(v)
		}
		return thousands(v, 2)
	}
	if compact && math.Abs(v) >= 10000 {
		return short(v)
	}
	if v != math.Trunc(v) {
		return thousands(v, 1)
	}
	return thousands(v, 0)
}

func trim(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

func short(v float64) string {
	for _, u := range []struct {
		d float64
		s string
	}{{1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if math.Abs(v) >= u.d {
			return trim(strconv.FormatFloat(v/u.d, 'f', 1, 64)) + u.s
		}
	}
	return trim(strconv.FormatFloat(v, 'f', 1, 64))
}

// thousands formats v with dec decimals and comma thousands separators.
func thousands(v float64, dec int) string {
	s := strconv.FormatFloat(math.Abs(v), 'f', dec, 64)
	intPart, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	if v < 0 {
		b.WriteString("−")
	}
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if frac != "" {
		b.WriteString("." + frac)
	}
	return b.String()
}

func duration(sec float64) string {
	s := int(math.Round(math.Abs(sec)))
	sign := ""
	if sec < 0 {
		sign = "−"
	}
	switch {
	case s >= 3600:
		return fmt.Sprintf("%s%dh %02dm", sign, s/3600, s%3600/60)
	case s >= 60:
		return fmt.Sprintf("%s%dm %02ds", sign, s/60, s%60)
	}
	return fmt.Sprintf("%s%ds", sign, s)
}
