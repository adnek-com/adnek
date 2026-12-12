package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestWriter(t *testing.T) {
	var b bytes.Buffer
	w, err := NewWriter(&b, "Pages: top/list")
	if err != nil {
		t.Fatal(err)
	}
	_ = w.WriteRow([]any{"Page", "Visitors", "Bounce rate"})
	_ = w.WriteRow([]any{"/a<b>&\x01", Num{V: 1234}, Num{V: 41.25, Format: Decimal}})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range z.File {
		r, _ := f.Open()
		data, _ := io.ReadAll(r)
		parts[f.Name] = string(data)
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			if err := xml.Unmarshal(data, new(struct{})); err != nil {
				t.Fatalf("%s is not XML: %v", f.Name, err)
			}
		}
	}
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml"} {
		if _, ok := parts[name]; !ok {
			t.Fatalf("missing %s", name)
		}
	}
	sheet := parts["xl/worksheets/sheet1.xml"]
	for _, want := range []string{
		`<c r="A1" t="inlineStr" s="1"><is><t xml:space="preserve">Page</t></is></c>`,
		`<t xml:space="preserve">/a&lt;b&gt;&amp;</t>`,
		`<c r="B2" s="2"><v>1234</v></c>`,
		`<c r="C2" s="3"><v>41.25</v></c>`,
	} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("sheet lacks %s:\n%s", want, sheet)
		}
	}
	if !strings.Contains(parts["xl/workbook.xml"], `name="Pages- top-list"`) {
		t.Fatal(parts["xl/workbook.xml"])
	}
}

func TestCol(t *testing.T) {
	for i, want := range map[int]string{0: "A", 25: "Z", 26: "AA", 701: "ZZ", 702: "AAA"} {
		if got := col(i); got != want {
			t.Fatalf("col(%d) = %s, want %s", i, got, want)
		}
	}
}
