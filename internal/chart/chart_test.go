package chart

import (
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/semantic"
)

func fields(id string) Field {
	return map[string]Field{
		"visitors":    {Name: "Visitors", Unit: semantic.UnitCount, Good: "up"},
		"pageviews":   {Name: "Pageviews", Unit: semantic.UnitCount, Good: "up"},
		"bounce_rate": {Name: "Bounce rate", Unit: semantic.UnitPercent, Good: "down"},
		"channel":     {Name: "Channel"},
		"page":        {Name: "Page"},
	}[id]
}

func timeseries() *semantic.Result {
	res := &semantic.Result{Columns: []semantic.Column{{ID: "date", Kind: "time", Type: "datetime"},
		{ID: "visitors", Kind: "metric", Type: "number"}, {ID: "pageviews", Kind: "metric", Type: "number"}}}
	cmp := &semantic.Comparison{}
	for i := range 30 {
		day := "2026-03-" + two(i+1)
		res.Rows = append(res.Rows, []any{day + "T00:00:00Z", 1000 + 400*math.Sin(float64(i)/3), 2600 + 900*math.Cos(float64(i)/4)})
		cmp.Rows = append(cmp.Rows, []any{day, 900 + 300*math.Sin(float64(i)/3+1), 2000.0})
	}
	res.Comparison = cmp
	return res
}

func two(i int) string { return string([]byte{byte('0' + i/10), byte('0' + i%10)}) }

func breakdown(hostile string) *semantic.Result {
	return &semantic.Result{Columns: []semantic.Column{{ID: "channel", Kind: "dimension", Type: "string"},
		{ID: "visitors", Kind: "metric", Type: "number"}, {ID: "bounce_rate", Kind: "metric", Type: "number"}},
		Rows: [][]any{{"Search", 5120, 41.5}, {"Direct", 3300, 52.0}, {hostile, 1200, 38.25}, {"Social", 800, 61.0},
			{"Email", 400, 22.0}, {"Referral", 300, 47.0}, {"Paid", 200, 55.5}, {"Own websites", 150, 30.0}, {"Other ads", 90, 70.0}}}
}

const hostile = `<script>alert(1)</script>"&'` + "\u202e\x00evil"

// TestRender renders every kind in both themes, as SVG (well-formed XML, the labels as text) and PNG (decodable, the
// requested size). ADNEK_CHART_OUT=<dir> writes the files for a visual check.
func TestRender(t *testing.T) {
	out := os.Getenv("ADNEK_CHART_OUT")
	for _, k := range Kinds {
		for _, dark := range []bool{false, true} {
			res := breakdown(hostile)
			if k == Line || k == Area || k == Bar || k == StackedBar {
				res = timeseries()
			}
			if k == KPI {
				res = &semantic.Result{Columns: timeseries().Columns[1:], Rows: [][]any{{12345, 30120.5}},
					Comparison: &semantic.Comparison{Rows: [][]any{{10000, 31000}}}}
			}
			o := Options{Kind: k, Width: 800, Height: 400, Dark: dark, Title: "Visitors by channel " + hostile}
			d := FromResult(res, k, fields)
			svg, err := SVG(o, d)
			if err != nil {
				t.Fatalf("%s svg: %v", k, err)
			}
			checkSVG(t, string(k), svg)
			pb, err := PNG(o, d)
			if err != nil {
				t.Fatalf("%s png: %v", k, err)
			}
			img, err := png.Decode(bytes.NewReader(pb))
			if err != nil || img.Bounds().Dx() != 800 || img.Bounds().Dy() != 400 {
				t.Fatalf("%s png: %v %v", k, err, img.Bounds())
			}
			if out != "" {
				name := string(k)
				if dark {
					name += "-dark"
				}
				_ = os.WriteFile(filepath.Join(out, name+".svg"), svg, 0o644)
				_ = os.WriteFile(filepath.Join(out, name+".png"), pb, 0o644)
			}
		}
	}
}

// checkSVG parses svg as XML and fails on any element other than the chart's own (no script, no foreign object) and
// on raw markup of a label.
func checkSVG(t *testing.T, name string, svg []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(svg))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%s: invalid SVG: %v", name, err)
		}
		if se, ok := tok.(xml.StartElement); ok {
			switch se.Name.Local {
			case "svg", "path", "text", "title":
			default:
				t.Fatalf("%s: unexpected element <%s>", name, se.Name.Local)
			}
			for _, a := range se.Attr {
				if strings.HasPrefix(strings.ToLower(a.Name.Local), "on") || a.Name.Local == "href" {
					t.Fatalf("%s: unexpected attribute %s", name, a.Name.Local)
				}
			}
		}
	}
	if s := string(svg); strings.Contains(s, "<script") || strings.Contains(s, "\u202e") {
		t.Fatalf("%s: label not escaped or cleaned", name)
	}
}

func TestHostileLabelIsText(t *testing.T) {
	svg, err := SVG(Options{Kind: Table, Width: 600, Height: 400}, FromResult(breakdown(hostile), Table, fields))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), "&lt;script&gt;alert(1)&lt;/script&gt;&quot;&amp;&apos;evil") {
		t.Errorf("hostile label not drawn as escaped text:\n%s", svg)
	}
}

// TestGolden pins the SVG of each kind (a hash: the drawing code changed when it moves; update with
// ADNEK_CHART_GOLDEN=1 after checking the images).
func TestGolden(t *testing.T) {
	var b strings.Builder
	for _, k := range Kinds {
		res := breakdown("Referral")
		if k == Line || k == Area || k == Bar || k == StackedBar {
			res = timeseries()
		}
		svg, err := SVG(Options{Kind: k, Width: 640, Height: 320}, FromResult(res, k, fields))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(svg)
		b.WriteString(string(k) + " " + fmt.Sprintf("%x", sum[:8]) + "\n")
	}
	path := filepath.Join("testdata", "golden.txt")
	if os.Getenv("ADNEK_CHART_GOLDEN") != "" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.String(); got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("SVG output changed:\n%s\nwant:\n%s", got, want)
	}
}

func TestFromResultPivot(t *testing.T) {
	res := &semantic.Result{Columns: []semantic.Column{{ID: "date", Kind: "time"}, {ID: "channel", Kind: "dimension"},
		{ID: "visitors", Kind: "metric"}}}
	for i, ch := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		res.Rows = append(res.Rows, []any{"2026-03-01", ch, i + 1}, []any{"2026-03-02", ch, 2 * (i + 1)})
	}
	d := FromResult(res, StackedBar, fields)
	if len(d.Categories) != 2 || len(d.Series) != maxParts || d.Series[0].Name != "j" || !d.Series[maxParts-1].Other {
		t.Fatalf("pivot = %+v", d)
	}
	if got := d.Series[maxParts-1].Values; got[0] != 1+2+3 || got[1] != 2+4+6 {
		t.Errorf("other = %v", got)
	}
}

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		v       float64
		unit    string
		compact bool
		want    string
	}{
		{1234567, semantic.UnitCount, false, "1,234,567"}, {1234567, semantic.UnitCount, true, "1.2M"},
		{41.26, semantic.UnitPercent, false, "41.3%"}, {125, semantic.UnitSeconds, false, "2m 05s"},
		{1234.5, semantic.UnitCurrency, false, "1,234.50"}, {math.NaN(), "", false, "–"}, {-1500, semantic.UnitCount, false, "−1,500"},
	} {
		if got := formatValue(c.v, c.unit, c.compact); got != c.want {
			t.Errorf("formatValue(%v, %s) = %q, want %q", c.v, c.unit, got, c.want)
		}
	}
}

func TestOptionsChecked(t *testing.T) {
	if _, err := SVG(Options{Kind: "radar", Width: 800, Height: 400}, Data{}); err == nil {
		t.Error("unknown kind accepted")
	}
	if _, err := PNG(Options{Kind: Line, Width: 10000, Height: 400}, Data{}); err == nil {
		t.Error("oversized chart accepted")
	}
}
