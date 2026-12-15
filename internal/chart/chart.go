// Package chart renders analytics charts on the server, as SVG and as PNG, in the web UI's chart style (the tokens
// of web/src/lib/chart-theme.ts, the Geist font): line, area, bar, stacked bar, pie, donut, table and KPI tiles.
// One drawing routine per kind targets a small canvas with two backends (canvas.go): SVG text, and a raster image
// drawn with golang.org/x/image (anti-aliased paths, the embedded Geist TTFs). No headless browser.
//
// Labels may be text sent by visitors (page titles, referrers): they are only ever drawn as text (escaped in SVG),
// stripped of control characters and capped (label).
package chart

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Kind is a chart type.
type Kind string

// Chart kinds.
const (
	Line       Kind = "line"
	Area       Kind = "area"
	Bar        Kind = "bar"
	StackedBar Kind = "stacked_bar"
	Pie        Kind = "pie"
	Donut      Kind = "donut"
	Table      Kind = "table"
	KPI        Kind = "kpi"
)

// Kinds lists every chart kind.
var Kinds = []Kind{Line, Area, Bar, StackedBar, Pie, Donut, Table, KPI}

// Size limits in pixels.
const (
	MinWidth, MaxWidth   = 240, 1600
	MinHeight, MaxHeight = 120, 1200
)

// Options say what to draw.
type Options struct {
	Kind          Kind
	Width, Height int
	Dark          bool
	Title         string
}

// Series is one line, bar series or set of slices; NaN is a missing value.
type Series struct {
	Name    string
	Values  []float64
	Compare bool // the comparison period: dashed, in the compare colour
	Other   bool // the rest of the values: in the "other" colour
}

// KPITile is one key figure.
type KPITile struct {
	Label, Value, Change string
	Tone                 int // 1 better, -1 worse, 0 neutral
}

// Data is what a chart shows: categories and series (cartesian kinds, pie and donut), or a table, or KPI tiles.
type Data struct {
	Categories []string
	Series     []Series
	Unit       string // of the series values: axis and pie labels (semantic units: count, percent, seconds ...)
	Header     []string
	Numeric    []bool // per table column: right-aligned
	Rows       [][]string
	KPIs       []KPITile
}

// Theme is the chart palette of the web UI (web/src/lib/chart-theme.ts, lightTokens and darkTokens).
type Theme struct {
	surface, fg, fgMuted, fgSubtle, grid, axis, border, compare, other, success, danger rgba
	series                                                                              []rgba
	areaOpacity                                                                         float64
}

func theme(dark bool) Theme {
	if dark {
		return Theme{surface: hex("#15171a"), fg: hex("#f5f7f9"), fgMuted: hex("#a0a5ab"), fgSubtle: hex("#969ba1"),
			grid: hex("#222629"), axis: hex("#34383d"), border: hex("#282c30"), compare: hex("#6e747a"), other: hex("#70767c"),
			success: hex("#58cd78"), danger: hex("#f57373"), areaOpacity: 0.14,
			series: hexes("#1fae9d", "#e8793a", "#5b8ff0", "#c99415", "#e0649f", "#6fae38", "#9580f0", "#ea5f5f")}
	}
	return Theme{surface: hex("#ffffff"), fg: hex("#0e1012"), fgMuted: hex("#5e646a"), fgSubtle: hex("#62686e"),
		grid: hex("#e6e9ec"), axis: hex("#ccd0d4"), border: hex("#dde0e3"), compare: hex("#8d9399"), other: hex("#80868c"),
		success: hex("#1d7d3e"), danger: hex("#c2272d"), areaOpacity: 0.1,
		series: hexes("#0e9384", "#e2702e", "#3e74e0", "#bf8a0c", "#d6509a", "#5f9a2a", "#7c5ce6", "#dc4a4a")}
}

func hexes(s ...string) []rgba {
	out := make([]rgba, len(s))
	for i, h := range s {
		out[i] = hex(h)
	}
	return out
}

func (t Theme) color(s Series, i int) rgba {
	switch {
	case s.Compare:
		return t.compare
	case s.Other:
		return t.other
	}
	return t.series[i%len(t.series)]
}

// Type sizes of the web UI (tick and legend labels 12 px, title 14 px, table 13 px, KPI value 28 px).
const (
	pad       = 16.0
	tickSize  = 12.0
	titleSize = 14.0
	cellSize  = 13.0
	kpiSize   = 28.0
)

// maxLabel caps a label (runes) before it is fitted to its space.
const maxLabel = 80

// label strips control, bidi and zero-width characters from s and caps it: labels may be text sent by visitors.
func label(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || (r >= 0x200B && r <= 0x200F) ||
			r == 0x2060 || r == 0xFEFF || r == 0xFFFD {
			continue
		}
		if n == maxLabel {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func (o Options) check() error {
	if !slices.Contains(Kinds, o.Kind) {
		return fmt.Errorf("unknown chart type %q", o.Kind)
	}
	if o.Width < MinWidth || o.Width > MaxWidth || o.Height < MinHeight || o.Height > MaxHeight {
		return fmt.Errorf("size must be %d-%d × %d-%d pixels", MinWidth, MaxWidth, MinHeight, MaxHeight)
	}
	return nil
}

// SVG renders the chart as an SVG document.
func SVG(o Options, d Data) ([]byte, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	if err := loadFonts(); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="%s" role="img">`+"\n",
		o.Width, o.Height, o.Width, o.Height, fontFamily)
	if o.Title != "" {
		fmt.Fprintf(&b, "<title>%s</title>\n", xmlText(label(o.Title)))
	}
	draw(svgCanvas{&b}, newFaces(), o, d)
	b.WriteString("</svg>\n")
	return b.Bytes(), nil
}

// PNG renders the chart as a PNG image of Width × Height pixels.
func PNG(o Options, d Data) ([]byte, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	if err := loadFonts(); err != nil {
		return nil, err
	}
	img := image.NewRGBA(image.Rect(0, 0, o.Width, o.Height))
	f := newFaces()
	draw(rasterCanvas{img: img, faces: f}, f, o, d)
	return encodePNG(img)
}

// errEmpty means there is nothing to draw: the chart says so in the image.
var errEmpty = errors.New("no data")

func draw(c canvas, f *faces, o Options, d Data) {
	t := theme(o.Dark)
	w, h := float64(o.Width), float64(o.Height)
	c.fill([]pt{{0, 0}, {w, 0}, {w, h}, {0, h}}, t.surface)
	top := pad
	if o.Title != "" {
		c.text(pad, top+titleSize, f.fit(label(o.Title), titleSize, true, w-2*pad), titleSize, true, start, t.fg)
		top += titleSize + 12
	}
	box := rect{pad, top, w - pad, h - pad}
	var err error
	switch o.Kind {
	case Table:
		err = drawTable(c, f, t, box, d)
	case KPI:
		err = drawKPIs(c, f, t, box, d)
	case Pie, Donut:
		err = drawPie(c, f, t, box, d, o.Kind == Donut)
	default:
		err = drawCartesian(c, f, t, box, d, o.Kind)
	}
	if err != nil {
		c.text(w/2, (box.y0+box.y1)/2, "No data in this period.", cellSize, false, middle, t.fgSubtle)
	}
}

type rect struct{ x0, y0, x1, y1 float64 }

func (r rect) w() float64 { return r.x1 - r.x0 }
func (r rect) h() float64 { return r.y1 - r.y0 }

// legend draws the series names in rows from the top of box and returns the height it used.
func legend(c canvas, f *faces, t Theme, box rect, series []Series) float64 {
	x, y := box.x0, box.y0
	rows := 1.0
	for i, s := range series {
		name := f.fit(label(s.Name), tickSize, false, box.w()/2)
		iw := 8 + 6 + f.width(name, tickSize, false)
		if x > box.x0 && x+iw > box.x1 {
			x, y = box.x0, y+18
			rows++
		}
		sq := roundedTop(x, y+2, 8, y+10, 2)
		c.fill(sq, t.color(s, i))
		c.text(x+14, y+10, name, tickSize, false, start, t.fgMuted)
		x += iw + 16
	}
	return rows*18 + 6
}

// ticks are 4-5 round values from lo to at least hi (splitNumber 4 in the web theme).
func ticks(lo, hi float64) []float64 {
	if hi <= lo {
		hi = lo + 1
	}
	raw := (hi - lo) / 4
	mag := math.Pow(10, math.Floor(math.Log10(raw)))
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*mag >= raw {
			step = m * mag
			break
		}
	}
	var out []float64
	for v := math.Floor(lo/step) * step; ; v += step {
		out = append(out, v)
		if v >= hi-step*1e-9 {
			break
		}
	}
	return out
}

func drawCartesian(c canvas, f *faces, t Theme, box rect, d Data, kind Kind) error {
	n := len(d.Categories)
	if n == 0 || len(d.Series) == 0 {
		return errEmpty
	}
	if len(d.Series) > 1 {
		box.y0 += legend(c, f, t, box, d.Series)
	}
	// value range
	lo, hi := 0.0, 0.0
	found := false
	for i := range n {
		pos, neg := 0.0, 0.0
		for _, s := range d.Series {
			v := s.Values[i]
			if math.IsNaN(v) {
				continue
			}
			found = true
			if kind == StackedBar {
				if v >= 0 {
					pos += v
				} else {
					neg += v
				}
				continue
			}
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
		lo, hi = math.Min(lo, neg), math.Max(hi, pos)
	}
	if !found {
		return errEmpty
	}
	ts := ticks(lo, hi)
	lo, hi = ts[0], ts[len(ts)-1]
	labels := make([]string, len(ts))
	lw := 0.0
	for i, v := range ts {
		labels[i] = formatValue(v, d.Unit, true)
		lw = math.Max(lw, f.width(labels[i], tickSize, false))
	}
	plot := rect{box.x0 + lw + 8, box.y0 + 6, box.x1, box.y1 - tickSize - 8}
	if plot.w() < 20 || plot.h() < 20 {
		return errEmpty
	}
	y := func(v float64) float64 { return plot.y1 - (v-lo)/(hi-lo)*plot.h() }
	for i, v := range ts {
		col := t.grid
		if v == 0 {
			col = t.axis
		}
		c.stroke([]pt{{plot.x0, y(v)}, {plot.x1, y(v)}}, 1, col)
		c.text(plot.x0-8, y(v)+4, labels[i], tickSize, false, end, t.fgSubtle)
	}
	bars := kind == Bar || kind == StackedBar
	var x func(i int) float64
	band := plot.w() / float64(n)
	if bars || n == 1 {
		x = func(i int) float64 { return plot.x0 + (float64(i)+0.5)*band }
	} else {
		x = func(i int) float64 { return plot.x0 + float64(i)*plot.w()/float64(n-1) }
	}
	// x labels, as many as fit (hideOverlap)
	cats := make([]string, n)
	cw := 0.0
	for i, s := range d.Categories {
		cats[i] = label(s)
		cw = math.Max(cw, math.Min(f.width(cats[i], tickSize, false), 140))
	}
	spacing := plot.w() / float64(max(n-1, 1))
	if bars || n == 1 {
		spacing = band
	}
	step := max(1, int(math.Ceil((cw+12)/spacing)))
	for i := 0; i < n; i += step {
		s := f.fit(cats[i], tickSize, false, math.Max(spacing*float64(step)-8, 24))
		tw := f.width(s, tickSize, false)
		cx := math.Max(plot.x0+tw/2, math.Min(plot.x1-tw/2, x(i)))
		c.text(cx, box.y1, s, tickSize, false, middle, t.fgSubtle)
	}
	switch kind {
	case Bar:
		k := float64(len(d.Series))
		group := math.Min(band*0.7, 26*k)
		bw := math.Max(group/k-2, 1)
		for si, s := range d.Series {
			for i, v := range s.Values {
				if math.IsNaN(v) || v == 0 {
					continue
				}
				x0 := x(i) - group/2 + float64(si)*(group/k) + 1
				top, base := y(math.Max(v, 0)), y(math.Min(v, 0))
				if v < 0 {
					top, base = y(0), y(v)
					c.fill([]pt{{x0, top}, {x0 + bw, top}, {x0 + bw, base}, {x0, base}}, t.color(s, si))
					continue
				}
				c.fill(roundedTop(x0, top, bw, base, math.Min(4, bw/3)), t.color(s, si))
			}
		}
	case StackedBar:
		bw := math.Max(math.Min(band*0.7, 24), 1)
		for i := range n {
			pos, neg := 0.0, 0.0
			last := -1
			for si, s := range d.Series {
				if v := s.Values[i]; !math.IsNaN(v) && v > 0 {
					last = si
				}
			}
			for si, s := range d.Series {
				v := s.Values[i]
				if math.IsNaN(v) || v == 0 {
					continue
				}
				x0 := x(i) - bw/2
				if v > 0 {
					r := 0.0
					if si == last {
						r = math.Min(4, bw/3)
					}
					c.fill(roundedTop(x0, y(pos+v), bw, y(pos), r), t.color(s, si))
					pos += v
				} else {
					c.fill([]pt{{x0, y(neg)}, {x0 + bw, y(neg)}, {x0 + bw, y(neg + v)}, {x0, y(neg + v)}}, t.color(s, si))
					neg += v
				}
			}
		}
	default: // line, area: comparison series first, below the others
		order := make([]int, 0, len(d.Series))
		for i, s := range d.Series {
			if s.Compare {
				order = append(order, i)
			}
		}
		for i, s := range d.Series {
			if !s.Compare {
				order = append(order, i)
			}
		}
		for _, si := range order {
			s := d.Series[si]
			col := t.color(s, si)
			var seg []pt
			flush := func() {
				if kind == Area && !s.Compare && len(seg) > 1 {
					poly := append(slices.Clone(seg), pt{seg[len(seg)-1].x, y(math.Max(lo, 0))}, pt{seg[0].x, y(math.Max(lo, 0))})
					c.fill(poly, col.alpha(t.areaOpacity))
				}
				if s.Compare {
					c.stroke(seg, 2, col, 4, 4)
				} else {
					c.stroke(seg, 2, col)
				}
				if len(seg) == 1 || n <= 2 { // a lone value would be invisible (showLineSymbols)
					for _, p := range seg {
						c.fill(circle(p, 3, 12), col)
					}
				}
				seg = nil
			}
			for i, v := range s.Values {
				if math.IsNaN(v) {
					flush()
					continue
				}
				seg = append(seg, pt{x(i), y(v)})
			}
			flush()
		}
	}
	c.stroke([]pt{{plot.x0, plot.y1}, {plot.x1, plot.y1}}, 1, t.axis)
	return nil
}

func drawPie(c canvas, f *faces, t Theme, box rect, d Data, donut bool) error {
	if len(d.Series) == 0 {
		return errEmpty
	}
	s := d.Series[0]
	total := 0.0
	for _, v := range s.Values {
		if !math.IsNaN(v) && v > 0 {
			total += v
		}
	}
	if total <= 0 {
		return errEmpty
	}
	r := math.Min(box.h(), box.w()*0.45) / 2
	cen := pt{box.x0 + r, (box.y0 + box.y1) / 2}
	a := -math.Pi / 2
	var cuts []float64
	for i, v := range s.Values {
		if math.IsNaN(v) || v <= 0 {
			continue
		}
		sweep := v / total * 2 * math.Pi
		pts := append([]pt{cen}, arc(cen, r, a, a+sweep, max(2, int(sweep*24)))...)
		c.fill(pts, sliceColor(t, d, i))
		cuts = append(cuts, a)
		a += sweep
	}
	if len(cuts) > 1 { // slice gaps in the surface colour
		for _, ca := range cuts {
			c.stroke([]pt{cen, {cen.x + r*math.Cos(ca), cen.y + r*math.Sin(ca)}}, 2, t.surface)
		}
	}
	if donut {
		c.fill(circle(cen, r*0.6, 64), t.surface)
		c.text(cen.x, cen.y+6, formatValue(total, d.Unit, false), math.Min(kpiSize*0.8, r*0.35), true, middle, t.fg)
	}
	// legend: name, value, share
	lx := cen.x + r + 24
	lw := math.Min(box.x1-lx, 360)
	if lw < 60 {
		return nil
	}
	rowH := 22.0
	rows := min(len(s.Values), int(box.h()/rowH))
	y0 := cen.y - float64(rows)*rowH/2 + 14
	for i := range rows {
		v := s.Values[i]
		if math.IsNaN(v) {
			v = 0
		}
		yy := y0 + float64(i)*rowH
		c.fill(roundedTop(lx, yy-9, 8, yy-1, 2), sliceColor(t, d, i))
		val := formatValue(v, d.Unit, false) + "  " + fmt.Sprintf("%.1f%%", v/total*100)
		vw := f.width(val, tickSize, false)
		c.text(lx+lw, yy, val, tickSize, false, end, t.fgMuted)
		c.text(lx+14, yy, f.fit(label(d.Categories[i]), tickSize, false, lw-14-vw-12), tickSize, false, start, t.fg)
	}
	return nil
}

func sliceColor(t Theme, d Data, i int) rgba {
	if i < len(d.Categories) && d.Categories[i] == OtherLabel {
		return t.other
	}
	return t.series[i%len(t.series)]
}

func drawTable(c canvas, f *faces, t Theme, box rect, d Data) error {
	if len(d.Header) == 0 {
		return errEmpty
	}
	cols := len(d.Header)
	// column widths: the first (labels) takes what the numbers leave
	widths := make([]float64, cols)
	rest := box.w()
	for i := 1; i < cols; i++ {
		w := f.width(label(d.Header[i]), tickSize, true)
		for _, r := range d.Rows {
			if i < len(r) {
				w = math.Max(w, f.width(r[i], cellSize, false))
			}
		}
		widths[i] = math.Min(w+24, box.w()/2)
		rest -= widths[i]
	}
	widths[0] = math.Max(rest, 40)
	rowH := 32.0
	xs := make([]float64, cols+1)
	xs[0] = box.x0
	for i, w := range widths {
		xs[i+1] = xs[i] + w
	}
	cellX := func(i int) (float64, anchor) {
		if i < len(d.Numeric) && d.Numeric[i] {
			return xs[i+1], end
		}
		return xs[i], start
	}
	y := box.y0 + 20
	for i, h := range d.Header {
		x, a := cellX(i)
		c.text(x, y, f.fit(label(h), tickSize, true, widths[i]-8), tickSize, true, a, t.fgMuted)
	}
	y += 10
	c.stroke([]pt{{box.x0, y}, {box.x1, y}}, 1, t.border)
	fits := int((box.y1 - y - 18) / rowH)
	shown := min(len(d.Rows), max(fits, 0))
	if len(d.Rows) > 0 && shown == len(d.Rows)-1 { // room for the last row instead of the "more" line
		shown = min(len(d.Rows), int((box.y1-y)/rowH))
	}
	for _, r := range d.Rows[:shown] {
		for i := range min(len(r), cols) {
			x, a := cellX(i)
			col := t.fg
			if i > 0 && a == start {
				col = t.fgMuted
			}
			c.text(x, y+21, f.fit(label(r[i]), cellSize, false, widths[i]-8), cellSize, false, a, col)
		}
		y += rowH
		c.stroke([]pt{{box.x0, y}, {box.x1, y}}, 1, t.border)
	}
	if more := len(d.Rows) - shown; more > 0 {
		c.text(box.x0, y+18, fmt.Sprintf("+ %d more rows", more), tickSize, false, start, t.fgSubtle)
	}
	return nil
}

func drawKPIs(c canvas, f *faces, t Theme, box rect, d Data) error {
	n := len(d.KPIs)
	if n == 0 {
		return errEmpty
	}
	perRow := min(n, 4)
	rows := (n + perRow - 1) / perRow
	gap := 24.0
	tw := (box.w() - gap*float64(perRow-1)) / float64(perRow)
	th := math.Min(box.h()/float64(rows), 96)
	size := math.Min(kpiSize, th*0.4)
	for i, k := range d.KPIs {
		x := box.x0 + float64(i%perRow)*(tw+gap)
		y := box.y0 + float64(i/perRow)*th
		if i%perRow > 0 {
			c.stroke([]pt{{x - gap/2, y + 4}, {x - gap/2, y + th - 12}}, 1, t.border)
		}
		c.text(x, y+tickSize+2, f.fit(label(k.Label), tickSize, false, tw), tickSize, false, start, t.fgMuted)
		c.text(x, y+tickSize+10+size, f.fit(k.Value, size, true, tw), size, true, start, t.fg)
		if k.Change != "" {
			col := t.fgMuted
			switch k.Tone {
			case 1:
				col = t.success
			case -1:
				col = t.danger
			}
			c.text(x, y+tickSize+28+size, f.fit(k.Change, tickSize, false, tw), tickSize, false, start, col)
		}
	}
	return nil
}
