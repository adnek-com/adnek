package chart

import (
	"bytes"
	_ "embed"
	enchex "encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// The drawing surface: every chart is drawn once against canvas, which writes SVG (svgCanvas) or rasterizes into
// an image (rasterCanvas). Coordinates are pixels from the top-left corner. Text is measured with the embedded Geist
// fonts for both, so the layout is the same; an SVG viewer without Geist falls back to the web UI's stack.

//go:embed fonts/Geist-Regular.ttf
var geistRegular []byte

//go:embed fonts/Geist-SemiBold.ttf
var geistSemiBold []byte

// fontFamily is the web UI's chart font stack (web/src/lib/chart-theme.ts).
const fontFamily = `Geist, 'Geist Fallback', system-ui, sans-serif`

var (
	fontsOnce sync.Once
	fonts     [2]*sfnt.Font // regular, semibold
	fontsErr  error
)

func loadFonts() error {
	fontsOnce.Do(func() {
		for i, b := range [][]byte{geistRegular, geistSemiBold} {
			if fonts[i], fontsErr = opentype.Parse(b); fontsErr != nil {
				return
			}
		}
	})
	return fontsErr
}

type pt struct{ x, y float64 }

// rgba is a colour with an opacity 0-1.
type rgba struct {
	r, g, b uint8
	a       float64
}

// hex parses "#rrggbb" (the theme's own constants).
func hex(s string) rgba {
	b, err := enchex.DecodeString(strings.TrimPrefix(s, "#"))
	if err != nil || len(b) != 3 {
		panic("chart: bad colour " + s)
	}
	return rgba{b[0], b[1], b[2], 1}
}

func (c rgba) alpha(a float64) rgba { c.a = a; return c }

func (c rgba) hex() string { return fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b) }

func (c rgba) nrgba() color.NRGBA {
	return color.NRGBA{c.r, c.g, c.b, uint8(math.Round(c.a * 255))}
}

type anchor int

const (
	start anchor = iota
	middle
	end
)

type canvas interface {
	// fill fills the closed polygon pts.
	fill(pts []pt, c rgba)
	// stroke strokes the polyline pts with round caps and joins; dash (on, off) is optional.
	stroke(pts []pt, width float64, c rgba, dash ...float64)
	// text draws s with its baseline at y.
	text(x, y float64, s string, size float64, bold bool, a anchor, c rgba)
}

// faces measures (and the raster canvas draws) text; one per render, as opentype faces are not safe for concurrent use.
type faces struct{ m map[[2]int]font.Face }

func newFaces() *faces { return &faces{m: map[[2]int]font.Face{}} }

func (f *faces) face(size float64, bold bool) font.Face {
	k := [2]int{int(size * 4), 0}
	if bold {
		k[1] = 1
	}
	if fc, ok := f.m[k]; ok {
		return fc
	}
	fc, err := opentype.NewFace(fonts[k[1]], &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingNone})
	if err != nil { // cannot happen with the embedded fonts and a positive size
		panic(err)
	}
	f.m[k] = fc
	return fc
}

func (f *faces) width(s string, size float64, bold bool) float64 {
	return float64(font.MeasureString(f.face(size, bold), s)) / 64
}

// fit shortens s with an ellipsis until it is at most w wide.
func (f *faces) fit(s string, size float64, bold bool, w float64) string {
	if f.width(s, size, bold) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 {
		r = r[:len(r)-1]
		if t := strings.TrimRight(string(r), " ") + "…"; f.width(t, size, bold) <= w {
			return t
		}
	}
	return ""
}

// svgCanvas writes SVG elements. Every text goes through xmlText, so labels sent by visitors stay text.
type svgCanvas struct {
	b *bytes.Buffer
}

func num(v float64) string { return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64) }

func pathData(pts []pt, closed bool) string {
	var b strings.Builder
	for i, p := range pts {
		if i == 0 {
			b.WriteString("M")
		} else {
			b.WriteString("L")
		}
		b.WriteString(num(p.x) + " " + num(p.y))
	}
	if closed {
		b.WriteString("Z")
	}
	return b.String()
}

func opacity(attr string, c rgba) string {
	if c.a >= 1 {
		return ""
	}
	return fmt.Sprintf(` %s="%s"`, attr, num(c.a))
}

func (s svgCanvas) fill(pts []pt, c rgba) {
	if len(pts) < 3 {
		return
	}
	fmt.Fprintf(s.b, `<path d="%s" fill="%s"%s/>`+"\n", pathData(pts, true), c.hex(), opacity("fill-opacity", c))
}

func (s svgCanvas) stroke(pts []pt, w float64, c rgba, dash ...float64) {
	if len(pts) < 2 {
		return
	}
	d := ""
	if len(dash) == 2 {
		d = fmt.Sprintf(` stroke-dasharray="%s %s"`, num(dash[0]), num(dash[1]))
	}
	fmt.Fprintf(s.b, `<path d="%s" fill="none" stroke="%s" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"%s%s/>`+"\n",
		pathData(pts, false), c.hex(), num(w), opacity("stroke-opacity", c), d)
}

func (s svgCanvas) text(x, y float64, t string, size float64, bold bool, a anchor, c rgba) {
	if t == "" {
		return
	}
	weight := "400"
	if bold {
		weight = "600"
	}
	fmt.Fprintf(s.b, `<text x="%s" y="%s" font-size="%s" font-weight="%s" text-anchor="%s" fill="%s">%s</text>`+"\n",
		num(x), num(y), num(size), weight, [...]string{"start", "middle", "end"}[a], c.hex(), xmlText(t))
}

// xmlText escapes s for XML text content and drops what XML 1.0 forbids (control characters, invalid UTF-8).
func xmlText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == utf8.RuneError || r < 0x20 || (r >= 0x7f && r < 0xa0) || r == 0xfffe || r == 0xffff:
			continue
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '&':
			b.WriteString("&amp;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rasterCanvas draws into an RGBA image: shapes through x/image/vector (anti-aliased), text with the Geist faces.
type rasterCanvas struct {
	img   *image.RGBA
	faces *faces
}

// paint fills polys in c, rasterizing only their bounding box.
func (r rasterCanvas) paint(c rgba, polys ...[]pt) {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range polys {
		for _, q := range p {
			x0, y0, x1, y1 = math.Min(x0, q.x), math.Min(y0, q.y), math.Max(x1, q.x), math.Max(y1, q.y)
		}
	}
	box := image.Rect(int(math.Floor(x0)), int(math.Floor(y0)), int(math.Ceil(x1))+1, int(math.Ceil(y1))+1).Intersect(r.img.Bounds())
	if box.Empty() {
		return
	}
	z := vector.NewRasterizer(box.Dx(), box.Dy())
	ox, oy := float64(box.Min.X), float64(box.Min.Y)
	for _, p := range polys {
		if len(p) < 3 {
			continue
		}
		if area(p) < 0 { // one winding for every polygon: overlapping parts add up instead of cancelling
			p = reversed(p)
		}
		z.MoveTo(float32(p[0].x-ox), float32(p[0].y-oy))
		for _, q := range p[1:] {
			z.LineTo(float32(q.x-ox), float32(q.y-oy))
		}
		z.ClosePath()
	}
	z.Draw(r.img, box, image.NewUniform(c.nrgba()), image.Point{})
}

func (r rasterCanvas) fill(pts []pt, c rgba) {
	if len(pts) >= 3 {
		r.paint(c, pts)
	}
}

func (r rasterCanvas) stroke(pts []pt, w float64, c rgba, dash ...float64) {
	var polys [][]pt
	for _, seg := range dashed(pts, dash) {
		for i := 1; i < len(seg); i++ {
			polys = append(polys, segmentQuad(seg[i-1], seg[i], w/2))
		}
		for _, p := range seg { // round caps and joins
			polys = append(polys, circle(p, w/2, 12))
		}
	}
	if len(polys) > 0 {
		r.paint(c, polys...)
	}
}

func (r rasterCanvas) text(x, y float64, s string, size float64, bold bool, a anchor, c rgba) {
	if s == "" {
		return
	}
	switch a {
	case middle:
		x -= r.faces.width(s, size, bold) / 2
	case end:
		x -= r.faces.width(s, size, bold)
	}
	d := font.Drawer{Dst: r.img, Src: image.NewUniform(c.nrgba()), Face: r.faces.face(size, bold),
		Dot: fixed.Point26_6{X: fixed.Int26_6(x * 64), Y: fixed.Int26_6(y * 64)}}
	d.DrawString(s)
}

func encodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	e := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := e.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Geometry helpers.

func area(p []pt) float64 {
	s := 0.0
	for i := range p {
		q := p[(i+1)%len(p)]
		s += p[i].x*q.y - q.x*p[i].y
	}
	return s / 2
}

func reversed(p []pt) []pt {
	out := make([]pt, len(p))
	for i, q := range p {
		out[len(p)-1-i] = q
	}
	return out
}

func segmentQuad(a, b pt, h float64) []pt {
	dx, dy := b.x-a.x, b.y-a.y
	l := math.Hypot(dx, dy)
	if l == 0 {
		return nil
	}
	nx, ny := -dy/l*h, dx/l*h
	return []pt{{a.x + nx, a.y + ny}, {b.x + nx, b.y + ny}, {b.x - nx, b.y - ny}, {a.x - nx, a.y - ny}}
}

func circle(c pt, r float64, n int) []pt {
	return arc(c, r, 0, 2*math.Pi, n)
}

// arc returns n+1 points on the circle around c from angle a0 to a1 (radians, clockwise on screen from 3 o'clock).
func arc(c pt, r, a0, a1 float64, n int) []pt {
	out := make([]pt, 0, n+1)
	for i := 0; i <= n; i++ {
		a := a0 + (a1-a0)*float64(i)/float64(n)
		out = append(out, pt{c.x + r*math.Cos(a), c.y + r*math.Sin(a)})
	}
	return out
}

// dashed splits the polyline pts into its dashes (on, off); without dash it is one piece.
func dashed(pts []pt, dash []float64) [][]pt {
	if len(dash) != 2 || dash[0] <= 0 || dash[1] <= 0 {
		return [][]pt{pts}
	}
	var out [][]pt
	on, left := true, dash[0]
	cur := []pt{}
	if len(pts) > 0 {
		cur = append(cur, pts[0])
	}
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		l := math.Hypot(b.x-a.x, b.y-a.y)
		pos := 0.0
		for l-pos > left {
			pos += left
			p := pt{a.x + (b.x-a.x)*pos/l, a.y + (b.y-a.y)*pos/l}
			if on {
				out = append(out, append(cur, p))
			}
			cur = []pt{p}
			on = !on
			left = dash[0]
			if !on {
				left = dash[1]
			}
		}
		left -= l - pos
		if on {
			cur = append(cur, b)
		} else {
			cur = []pt{b}
		}
	}
	if on && len(cur) > 1 {
		out = append(out, cur)
	}
	return out
}

// roundedTop is a bar from (x, y) to (x+w, base) with its top corners rounded by r (a negative bar, y below base, is
// drawn square).
func roundedTop(x, y, w, base, r float64) []pt {
	if y >= base || r <= 0 {
		return []pt{{x, y}, {x + w, y}, {x + w, base}, {x, base}}
	}
	r = math.Min(r, math.Min(w/2, base-y))
	out := []pt{{x, base}}
	out = append(out, arc(pt{x + r, y + r}, r, math.Pi, 1.5*math.Pi, 4)...)
	out = append(out, arc(pt{x + w - r, y + r}, r, 1.5*math.Pi, 2*math.Pi, 4)...)
	return append(out, pt{x + w, base})
}
