package pdf

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

func sample(rows int) Report {
	t := &Table{Title: "Top pages", Columns: []string{"Page", "Visitors", "Share"}}
	for i := range rows {
		t.Rows = append(t.Rows, []Cell{{Text: fmt.Sprintf("/docs/page-%d-with-a-rather-long-path-that-needs-shortening-to-fit-the-column", i)},
			{Text: strconv.Itoa(1000 - i)}, {Text: "1.0 %"}})
	}
	vals, prev := make([]float64, 30), make([]float64, 30)
	labels := make([]string, 30)
	for i := range vals {
		vals[i], prev[i], labels[i] = float64(800+i*13%170), float64(700+i*7%150), fmt.Sprintf("%d Nov", i+1)
	}
	return Report{
		Title: "Pages · example.com", Subtitle: "1 – 30 Nov 2026 · compared with 1 – 31 Oct 2026 · Größe € “quoted” 日本",
		Footer: "adnek Analytics · aggregated data only", Created: time.Date(2026, 12, 10, 14, 3, 0, 0, time.UTC),
		Blocks: []Block{
			{KPIs: []KPI{{"Visitors", "23,277", "▲ 12 %", "good"}, {"Visits", "37,913", "▲ 8.1 %", "good"},
				{"Bounce rate", "41.2 %", "▼ 0.6 pp", "good"}, {"Visit duration", "2 min 4 s", "▼ 3.0 %", "bad"}, {"Pageviews", "136,483", "0 %", "neutral"}}},
			{Chart: &Chart{Title: "Visitors per day", Labels: labels, Values: vals, Previous: prev,
				Legend: "Visitors 1 – 30 Nov 2026", PrevLegend: "Previous period 1 – 31 Oct 2026"}},
			{Table: t},
			{Note: "Goals: could not be computed"},
		},
	}
}

func TestRender(t *testing.T) {
	b, err := Render(sample(80))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatal("not a PDF")
	}
	// 80 rows do not fit on page 1: the table continues.
	if got := regexp.MustCompile(`/Count (\d+)`).FindSubmatch(b); got == nil || string(got[1]) != "3" {
		t.Fatalf("pages = %s, want 3", got)
	}
	// Every xref offset points at its object.
	m := regexp.MustCompile(`(?s)xref\n0 (\d+)\n0000000000 65535 f \n(.*)trailer`).FindSubmatch(b)
	if m == nil {
		t.Fatal("no xref")
	}
	for i, line := range bytes.Split(bytes.TrimSpace(m[2]), []byte("\n")) {
		off, _ := strconv.Atoi(string(line[:10]))
		if want := fmt.Sprintf("%d 0 obj", i+1); !bytes.HasPrefix(b[off:], []byte(want)) {
			t.Fatalf("xref %d points at %q", i+1, b[off:off+12])
		}
	}
	if dir := os.Getenv("ADNEK_PDF_OUT"); dir != "" { // eyeball the layout: ADNEK_PDF_OUT=/tmp go test ./internal/pdf
		_ = os.WriteFile(dir+"/sample.pdf", b, 0o600)
	}
}

func TestWinAnsi(t *testing.T) {
	if got := string(winAnsi("Größe €1 – “a” 日\n")); got != "Gr\xf6\xdfe \x801 \x96 \x93a\x94 ?" {
		t.Fatalf("winAnsi = %q", got)
	}
	if got := escape([]byte(`a(b)\`)); got != `a\(b\)\\` {
		t.Fatalf("escape = %q", got)
	}
}

func TestFit(t *testing.T) {
	if Width("Hello", 10, Regular) != 22.78 {
		t.Fatalf("width = %v", Width("Hello", 10, Regular))
	}
	s := Fit("a very long label that does not fit", 9, Regular, 60)
	if Width(s, 9, Regular) > 60 || s[len(s)-3:] != "…" {
		t.Fatalf("fit = %q", s)
	}
	if niceStep(230) != 250 || niceStep(0) != 1 || niceStep(9) != 10 {
		t.Fatal("niceStep")
	}
}
