// Package xlsx streams a one-sheet Excel workbook (Office Open XML) with stdlib archive/zip: a bold, frozen
// header row, then rows of text and number cells. Strings are inline, so rows
// go straight to the writer without a shared-strings table.
package xlsx

import (
	"archive/zip"
	"bufio"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// Number formats of number cells.
const (
	Integer = iota // #,##0
	Decimal        // #,##0.00
)

// Num is a number cell with its format.
type Num struct {
	V      float64
	Format int
}

// Writer writes one sheet row by row; call Close to finish the file.
type Writer struct {
	z   *zip.Writer
	w   *bufio.Writer
	row int
}

const (
	contentTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`
	rootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`
	workbookRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`
	// Cell styles: 0 default, 1 bold (header), 2 #,##0, 3 #,##0.00.
	styles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border/></borders><cellStyleXfs count="1"><xf/></cellStyleXfs><cellXfs count="4"><xf/><xf fontId="1" applyFont="1"/><xf numFmtId="3" applyNumberFormat="1"/><xf numFmtId="4" applyNumberFormat="1"/></cellXfs></styleSheet>`
)

// NewWriter starts a workbook with one sheet named sheet (Excel allows 31 characters, no []:*?/\).
func NewWriter(w io.Writer, sheet string) (*Writer, error) {
	z := zip.NewWriter(w)
	files := [][2]string{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRels},
		{"xl/_rels/workbook.xml.rels", workbookRels},
		{"xl/styles.xml", styles},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` + text(sheetName(sheet)) + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
	}
	for _, f := range files {
		fw, err := z.Create(f[0])
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(fw, f[1]); err != nil {
			return nil, err
		}
	}
	fw, err := z.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		return nil, err
	}
	b := bufio.NewWriterSize(fw, 32<<10)
	_, err = b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><sheetData>`)
	return &Writer{z: z, w: b}, err
}

// WriteRow writes one row; the first row is the bold header. Cells are string, Num, float64 or int.
func (x *Writer) WriteRow(cells []any) error {
	x.row++
	fmt.Fprintf(x.w, `<row r="%d">`, x.row)
	for i, c := range cells {
		ref := col(i) + strconv.Itoa(x.row)
		switch v := c.(type) {
		case Num:
			x.num(ref, v)
		case float64:
			x.num(ref, Num{V: v, Format: Decimal})
		case int:
			x.num(ref, Num{V: float64(v)})
		default:
			style := ""
			if x.row == 1 {
				style = ` s="1"`
			}
			fmt.Fprintf(x.w, `<c r="%s" t="inlineStr"%s><is><t xml:space="preserve">%s</t></is></c>`, ref, style, text(fmt.Sprint(v)))
		}
	}
	_, err := x.w.WriteString("</row>")
	return err
}

func (x *Writer) num(ref string, n Num) {
	if math.IsNaN(n.V) || math.IsInf(n.V, 0) {
		fmt.Fprintf(x.w, `<c r="%s"/>`, ref)
		return
	}
	fmt.Fprintf(x.w, `<c r="%s" s="%d"><v>%s</v></c>`, ref, 2+n.Format, strconv.FormatFloat(n.V, 'g', -1, 64))
}

// Close finishes the sheet and the zip.
func (x *Writer) Close() error {
	if _, err := x.w.WriteString("</sheetData></worksheet>"); err != nil {
		return err
	}
	if err := x.w.Flush(); err != nil {
		return err
	}
	return x.z.Close()
}

// col is the column letter of index i (0 = A, 26 = AA).
func col(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

// text escapes s for XML and drops characters XML 1.0 forbids (control characters other than tab, LF, CR).
func text(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xfffe || r == 0xffff {
			return -1
		}
		return r
	}, s)
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func sheetName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 31 {
		s = string(r[:31])
	}
	if s == "" {
		s = "Report"
	}
	return s
}
