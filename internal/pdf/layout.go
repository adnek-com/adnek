package pdf

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"
)

// Report is the content of a report PDF: a title, then blocks in order.
type Report struct {
	Title    string
	Subtitle string // period, comparison, filter
	Footer   string // left part of every page's footer
	PageOf   string // right part of every page's footer: "Page %d of %d" (the default) in the reader's language
	Created  time.Time
	Blocks   []Block
}

// Block is one part of a report; exactly one of its fields is set (Heading may come with NewPage).
type Block struct {
	Heading string // a site heading in a multi-site report
	NewPage bool   // start the block on a new page (unless the page is still empty)
	KPIs    []KPI
	Chart   *Chart
	Table   *Table
	Note    string // a muted line (a missing section, no data)
}

// KPI is one figure of a KPI strip. Change starts with ▲ or ▼ (drawn as a triangle); Tone is good, bad or
// neutral.
type KPI struct {
	Label, Value, Change, Tone string
}

// Chart is one metric over time with the previous period (aligned by index).
type Chart struct {
	Title      string
	Labels     []string // one per point (x axis: first, middle, last)
	Values     []float64
	Previous   []float64 // optional
	Legend     string    // "Visitors 1 – 30 Nov 2026"
	PrevLegend string    // "Previous period 1 – 31 Oct 2026"
	Format     func(float64) string
}

// Table is a top list: the first column is a label, the others numbers (right-aligned).
type Table struct {
	Title   string
	Columns []string
	Rows    [][]Cell
	Empty   string // shown when Rows is empty
}

// Cell is a table cell with an optional tone (good, bad).
type Cell struct {
	Text, Tone string
}

// Palette (design-system §3.2, §4.2, §4.4).
var (
	ink     = Hex("#0e1012")
	muted   = Hex("#5e646a")
	subtle  = Hex("#62686e")
	border  = Hex("#dde0e3")
	series1 = Hex("#0e9384")
	compare = Hex("#8d9399")
	tones   = map[string]Color{"good": Hex("#1d7d3e"), "bad": Hex("#c2272d"), "neutral": muted, "": ink}
)

const (
	margin  = 48.0
	content = PageWidth - 2*margin
	bottom  = PageHeight - margin - 24 // footer zone below
	kpiRow  = 58.0
	rowH    = 17.0
	chartH  = 130.0
)

type layout struct {
	doc  *Document
	page *Page
	y    float64
}

func (l *layout) newPage() {
	l.page, l.y = l.doc.NewPage(), margin
}

// need starts a new page unless h points still fit.
func (l *layout) need(h float64) {
	if l.y+h > bottom && l.y > margin {
		l.newPage()
	}
}

// Render lays the report out on A4 pages and returns the PDF.
func Render(r Report) ([]byte, error) {
	if r.Created.IsZero() {
		r.Created = time.Now()
	}
	l := &layout{doc: &Document{Title: r.Title, Created: r.Created}}
	l.newPage()
	p := l.page
	p.Text(margin, l.y+18, 18, Bold, ink, Fit(r.Title, 18, Bold, content))
	l.y += 26
	if r.Subtitle != "" {
		p.Text(margin, l.y+10, 9, Regular, muted, Fit(r.Subtitle, 9, Regular, content))
		l.y += 16
	}
	l.y += 6
	p.Line(margin, l.y, margin+content, l.y, 0.5, border)
	l.y += 14
	for _, b := range r.Blocks {
		switch {
		case b.Heading != "":
			if b.NewPage && l.y > margin+60 {
				l.newPage()
			}
			l.need(60)
			l.page.Text(margin, l.y+13, 13, Bold, ink, Fit(b.Heading, 13, Bold, content))
			l.y += 24
		case len(b.KPIs) > 0:
			l.kpis(b.KPIs)
		case b.Chart != nil:
			l.chart(*b.Chart)
		case b.Table != nil:
			l.table(*b.Table)
		case b.Note != "":
			l.need(18)
			l.page.Text(margin, l.y+10, 9, Regular, muted, Fit(b.Note, 9, Regular, content))
			l.y += 20
		}
	}
	n := len(l.doc.Pages)
	for i, pg := range l.doc.Pages {
		y := PageHeight - margin + 8
		pg.Line(margin, y-12, margin+content, y-12, 0.5, border)
		pageOf := r.PageOf
		if pageOf == "" {
			pageOf = "Page %d of %d"
		}
		pageNo := fmt.Sprintf(pageOf, i+1, n)
		pg.TextRight(margin+content, y, 7.5, Regular, subtle, pageNo)
		pg.Text(margin, y, 7.5, Regular, subtle, Fit(r.Footer, 7.5, Regular, content-Width(pageNo, 7.5, Regular)-16))
	}
	var out bytes.Buffer
	_, err := l.doc.WriteTo(&out)
	return out.Bytes(), err
}

// kpis draws a strip of up to 4 figures per row, divided by hairlines.
func (l *layout) kpis(ks []KPI) {
	per := min(len(ks), 4)
	w := content / float64(per)
	rows := (len(ks) + per - 1) / per
	l.need(float64(rows)*kpiRow + 18)
	p := l.page
	for i, k := range ks {
		x := margin + float64(i%per)*w
		y := l.y + float64(i/per)*kpiRow
		if i%per > 0 {
			p.Line(x, y+8, x, y+kpiRow-8, 0.5, border)
		}
		if i%per == 0 && i > 0 {
			p.Line(margin, y, margin+content, y, 0.5, border)
		}
		px := x + 10
		if i%per == 0 {
			px = x
		}
		inner := w - 20
		p.Text(px, y+16, 8, Regular, muted, Fit(strings.ToUpper(k.Label), 8, Regular, inner))
		p.Text(px, y+36, 16, Bold, ink, Fit(k.Value, 16, Bold, inner))
		change(p, px, y+50, k.Change, k.Tone)
	}
	l.y += float64(rows) * kpiRow
	p.Line(margin, l.y, margin+content, l.y, 0.5, border)
	l.y += 18
}

// change draws "▲ 12 %" with a vector triangle (the arrow is not in WinAnsi).
func change(p *Page, x, y float64, text, tone string) {
	c := tones[tone]
	switch {
	case strings.HasPrefix(text, "▲"):
		p.Fill([][2]float64{{x, y}, {x + 7, y}, {x + 3.5, y - 6}}, c)
		x += 10
	case strings.HasPrefix(text, "▼"):
		p.Fill([][2]float64{{x, y - 6}, {x + 7, y - 6}, {x + 3.5, y}}, c)
		x += 10
	}
	text = strings.TrimSpace(strings.TrimLeft(text, "▲▼"))
	p.Text(x, y, 8.5, Bold, c, text)
}

// chart draws a line chart with a wash, the previous period dashed, 4 grid lines and a legend.
func (l *layout) chart(c Chart) {
	l.need(chartH + 64)
	p := l.page
	p.Text(margin, l.y+10, 10, Bold, ink, Fit(c.Title, 10, Bold, content))
	l.y += 22
	format := c.Format
	if format == nil {
		format = func(v float64) string { return fmt.Sprint(v) }
	}
	top := 0.0
	for _, v := range append(append([]float64{}, c.Values...), c.Previous...) {
		top = math.Max(top, v)
	}
	step := niceStep(top / 4)
	top = step * 4
	labelW := 0.0
	for i := 0; i <= 4; i++ {
		labelW = math.Max(labelW, Width(format(step*float64(i)), 7.5, Regular))
	}
	x0, x1 := margin+labelW+8, margin+content
	y0, y1 := l.y+chartH, l.y // bottom, top
	for i := 0; i <= 4; i++ {
		y := y0 - float64(i)/4*chartH
		w, col := 0.5, border
		if i == 0 {
			w, col = 0.75, Hex("#ccd0d4")
		}
		p.Line(x0, y, x1, y, w, col)
		p.TextRight(x0-6, y+2.5, 7.5, Regular, subtle, format(step*float64(i)))
	}
	n := max(len(c.Values), len(c.Previous))
	at := func(i int, v float64) [2]float64 {
		x := x0
		if n > 1 {
			x += float64(i) / float64(n-1) * (x1 - x0)
		}
		return [2]float64{x, y0 - v/top*(y0-y1)}
	}
	line := func(vs []float64) [][2]float64 {
		pts := make([][2]float64, len(vs))
		for i, v := range vs {
			pts[i] = at(i, v)
		}
		return pts
	}
	cur := line(c.Values)
	if len(cur) > 1 {
		wash := append([][2]float64{{cur[0][0], y0}}, cur...)
		p.Fill(append(wash, [2]float64{cur[len(cur)-1][0], y0}), series1.Mix(0.1))
	}
	p.Polyline(line(c.Previous), 1.5, compare, 4, 4)
	p.Polyline(cur, 2, series1)
	if len(cur) == 1 {
		p.Fill([][2]float64{{cur[0][0] - 2, cur[0][1] - 2}, {cur[0][0] + 2, cur[0][1] - 2}, {cur[0][0] + 2, cur[0][1] + 2}, {cur[0][0] - 2, cur[0][1] + 2}}, series1)
	}
	if len(c.Labels) > 0 {
		ly := y0 + 12
		p.Text(x0, ly, 7.5, Regular, subtle, c.Labels[0])
		if len(c.Labels) > 2 {
			mid := c.Labels[len(c.Labels)/2]
			mx := at(len(c.Labels)/2, 0)[0]
			p.Text(mx-Width(mid, 7.5, Regular)/2, ly, 7.5, Regular, subtle, mid)
		}
		if len(c.Labels) > 1 {
			p.TextRight(x1, ly, 7.5, Regular, subtle, c.Labels[len(c.Labels)-1])
		}
	}
	ly := y0 + 28
	p.Line(x0, ly-3, x0+12, ly-3, 2, series1)
	p.Text(x0+16, ly, 7.5, Regular, muted, c.Legend)
	if len(c.Previous) > 0 && c.PrevLegend != "" {
		lx := x0 + 16 + Width(c.Legend, 7.5, Regular) + 18
		p.Line(lx, ly-3, lx+12, ly-3, 1.5, compare, 4, 4)
		p.Text(lx+16, ly, 7.5, Regular, muted, c.PrevLegend)
	}
	l.y = ly + 22
}

// niceStep rounds a grid step up to 1, 1.5, 2, 2.5, 3, 4, 5 or 6 times a power of ten (little headroom over the max).
func niceStep(v float64) float64 {
	if v <= 0 {
		return 1
	}
	e := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10} {
		if v <= m*e {
			return m * e
		}
	}
	return 10 * e
}

// table draws a top list; it continues on the next page with the header repeated.
func (l *layout) table(t Table) {
	full := 20 + 14 + float64(max(len(t.Rows), 1))*rowH
	if full <= bottom-margin {
		l.need(full) // a table that fits on one page is not split
	} else {
		l.need(20 + 14 + 3*rowH)
	}
	l.page.Text(margin, l.y+10, 10, Bold, ink, Fit(t.Title, 10, Bold, content))
	l.y += 20
	if len(t.Rows) == 0 {
		l.page.Text(margin, l.y+9, 9, Regular, muted, t.Empty)
		l.y += 26
		return
	}
	// Numeric columns get the width of their widest text; the label column takes the rest.
	ws := make([]float64, len(t.Columns))
	for i := 1; i < len(t.Columns); i++ {
		ws[i] = Width(strings.ToUpper(t.Columns[i]), 7.5, Regular)
		for _, r := range t.Rows {
			if i < len(r) {
				ws[i] = math.Max(ws[i], Width(r[i].Text, 9, Regular))
			}
		}
		ws[i] += 16
	}
	rest := content
	for _, w := range ws[1:] {
		rest -= w
	}
	ws[0] = math.Max(rest, 80)
	header := func() {
		p := l.page
		x := margin
		for i, c := range t.Columns {
			c = strings.ToUpper(c)
			if i == 0 {
				p.Text(x, l.y+9, 7.5, Bold, muted, Fit(c, 7.5, Bold, ws[0]-8))
			} else {
				p.TextRight(x+ws[i], l.y+9, 7.5, Bold, muted, c)
			}
			x += ws[i]
		}
		l.y += 14
		p.Line(margin, l.y, margin+content, l.y, 0.75, Hex("#ccd0d4"))
	}
	header()
	for _, r := range t.Rows {
		if l.y+rowH > bottom {
			l.newPage()
			l.page.Text(margin, l.y+9, 8, Regular, muted, Fit(t.Title+" (continued)", 8, Regular, content))
			l.y += 18
			header()
		}
		p := l.page
		x := margin
		for i, c := range r {
			if i >= len(ws) {
				break
			}
			if i == 0 {
				p.Text(x, l.y+12, 9, Regular, ink, Fit(c.Text, 9, Regular, ws[0]-8))
			} else {
				p.TextRight(x+ws[i], l.y+12, 9, Regular, tones[c.Tone], c.Text)
			}
			x += ws[i]
		}
		l.y += rowH
		p.Line(margin, l.y, margin+content, l.y, 0.5, border)
	}
	l.y += 18
}
