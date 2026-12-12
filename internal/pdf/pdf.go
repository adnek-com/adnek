// Package pdf writes small print-quality PDF documents (reports): vector text in the base-14 Helvetica fonts,
// lines, filled shapes. Stdlib only, no font embedding, no headless browser.
// Text is encoded as WinAnsi (Windows-1252); other characters print as "?".
// ponytail: base-14 fonts only; embed a subset TrueType font when non-Latin text has to print.
package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// A4 portrait in points.
const (
	PageWidth  = 595.28
	PageHeight = 841.89
)

// Color is an RGB colour, components 0-1.
type Color [3]float64

// Hex parses "#rrggbb".
func Hex(s string) Color {
	v, _ := strconv.ParseUint(strings.TrimPrefix(s, "#"), 16, 32)
	return Color{float64(v>>16&0xff) / 255, float64(v>>8&0xff) / 255, float64(v&0xff) / 255}
}

// Mix blends c with white: a = 1 is c, a = 0 is white (washes without transparency).
func (c Color) Mix(a float64) Color {
	return Color{1 - a + a*c[0], 1 - a + a*c[1], 1 - a + a*c[2]}
}

// Font is one of the two fonts of a document.
type Font int

// Fonts.
const (
	Regular Font = iota
	Bold
)

// Page is one page; coordinates are points from the top-left corner (y grows down).
type Page struct{ b bytes.Buffer }

func num(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func (p *Page) color(c Color, stroke bool) {
	op := "rg"
	if stroke {
		op = "RG"
	}
	fmt.Fprintf(&p.b, "%s %s %s %s\n", num(c[0]), num(c[1]), num(c[2]), op)
}

// Text draws s with its baseline at (x, y).
func (p *Page) Text(x, y, size float64, f Font, c Color, s string) {
	p.color(c, false)
	fmt.Fprintf(&p.b, "BT /F%d %s Tf %s %s Td (%s) Tj ET\n", f+1, num(size), num(x), num(PageHeight-y), escape(winAnsi(s)))
}

// TextRight draws s ending at x.
func (p *Page) TextRight(x, y, size float64, f Font, c Color, s string) {
	p.Text(x-Width(s, size, f), y, size, f, c, s)
}

// Line strokes a line; dash (on, off) is optional.
func (p *Page) Line(x1, y1, x2, y2, w float64, c Color, dash ...float64) {
	p.Polyline([][2]float64{{x1, y1}, {x2, y2}}, w, c, dash...)
}

// Polyline strokes connected points.
func (p *Page) Polyline(pts [][2]float64, w float64, c Color, dash ...float64) {
	if len(pts) < 2 {
		return
	}
	p.color(c, true)
	d := "[] 0 d"
	if len(dash) == 2 {
		d = fmt.Sprintf("[%s %s] 0 d", num(dash[0]), num(dash[1]))
	}
	fmt.Fprintf(&p.b, "%s w 1 J 1 j %s\n", num(w), d)
	p.path(pts)
	p.b.WriteString("S\n")
}

// Fill fills the polygon pts.
func (p *Page) Fill(pts [][2]float64, c Color) {
	if len(pts) < 3 {
		return
	}
	p.color(c, false)
	p.path(pts)
	p.b.WriteString("h f\n")
}

func (p *Page) path(pts [][2]float64) {
	for i, pt := range pts {
		op := "l"
		if i == 0 {
			op = "m"
		}
		fmt.Fprintf(&p.b, "%s %s %s\n", num(pt[0]), num(PageHeight-pt[1]), op)
	}
}

// Document is a list of pages with a title.
type Document struct {
	Title   string
	Created time.Time
	Pages   []*Page
}

// NewPage appends a page.
func (d *Document) NewPage() *Page {
	p := &Page{}
	d.Pages = append(d.Pages, p)
	return p
}

// WriteTo writes the PDF: catalog, pages, two fonts, info, one compressed content stream per page.
func (d *Document) WriteTo(w io.Writer) (int64, error) {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	n := len(d.Pages)
	kids := make([]string, n)
	for i := range n {
		kids[i] = fmt.Sprintf("%d 0 R", 6+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>")
	created := d.Created.UTC().Format("20060102150405Z")
	obj(fmt.Sprintf("<< /Title (%s) /Producer (adnek) /CreationDate (D:%s) >>", escape(winAnsi(d.Title)), created))
	for i, p := range d.Pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>",
			num(PageWidth), num(PageHeight), 7+2*i))
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		_, _ = zw.Write(p.b.Bytes())
		_ = zw.Close()
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", len(offsets), z.Len())
		out.Write(z.Bytes())
		out.WriteString("\nendstream\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.WriteTo(w)
}

// cp1252 maps the non-Latin-1 characters of Windows-1252 (0x80-0x9F).
var cp1252 = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87, 'ˆ': 0x88, '‰': 0x89, 'Š': 0x8a,
	'‹': 0x8b, 'Œ': 0x8c, 'Ž': 0x8e, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'˜': 0x98, '™': 0x99, 'š': 0x9a, '›': 0x9b, 'œ': 0x9c, 'ž': 0x9e, 'Ÿ': 0x9f,
	' ': ' ', ' ': ' ', '−': '-', '→': '>', '·': 0xb7,
}

// winAnsi encodes s as Windows-1252; unmappable characters become "?", control characters are dropped.
func winAnsi(s string) []byte {
	b := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r < 0x20:
		case r < 0x7f || r >= 0xa0 && r <= 0xff:
			b = append(b, byte(r)) //nolint:gosec // G115: r <= 0xff in this case
		default:
			if c, ok := cp1252[r]; ok {
				b = append(b, c)
			} else {
				b = append(b, '?')
			}
		}
	}
	return b
}

func escape(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		if c == '(' || c == ')' || c == '\\' {
			s.WriteByte('\\')
		}
		s.WriteByte(c)
	}
	return s.String()
}

// Width is the width of s in points.
func Width(s string, size float64, f Font) float64 {
	var w int
	for _, c := range winAnsi(s) {
		w += glyph(c, f)
	}
	return float64(w) * size / 1000
}

// Fit shortens s with an ellipsis so it is at most max points wide.
func Fit(s string, size float64, f Font, max float64) string {
	if Width(s, size, f) <= max {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && Width(string(r)+"…", size, f) > max {
		r = r[:len(r)-1]
	}
	return string(r) + "…"
}

// AFM advance widths of ASCII 32-126 (Helvetica, Helvetica-Bold).
var (
	helv = []int{278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
		556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
		1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
		667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
		333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
		556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584}
	helvBold = []int{278, 333, 474, 556, 556, 889, 722, 238, 333, 333, 389, 584, 278, 333, 278, 278,
		556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 333, 333, 584, 584, 584, 611,
		975, 722, 722, 722, 722, 667, 611, 778, 722, 278, 556, 722, 611, 833, 722, 778,
		667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 333, 278, 333, 584, 556,
		333, 556, 611, 556, 611, 556, 333, 611, 611, 278, 278, 556, 278, 889, 611, 611,
		611, 611, 389, 556, 333, 611, 556, 778, 556, 556, 500, 389, 280, 389, 584}
)

// latin1Base maps accented Latin-1 letters (0xC0-0xFF) to the ASCII letter of the same width.
const latin1Base = "AAAAAAACEEEEIIIIDNOOOOOxOUUUUYPsaaaaaaaceeeeiiiidnooooo/ouuuuypy"

func glyph(c byte, f Font) int {
	t := helv
	if f == Bold {
		t = helvBold
	}
	switch {
	case c >= 32 && c <= 126:
		return t[c-32]
	case c == 0x85 || c == 0x89 || c == 0x97: // … ‰ —
		return 1000
	case c == 0xc6 || c == 0xe6: // Æ æ
		return 889 + int(f)*111
	case c == 0xdf: // ß
		return 611
	case c >= 0xc0:
		b := latin1Base[c-0xc0]
		if b == 'i' {
			return 278 // dotless-width accented i
		}
		return t[b-32]
	}
	return 556
}
