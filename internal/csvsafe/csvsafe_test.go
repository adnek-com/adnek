package csvsafe

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCell(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1": "'=1+1", "+49 30": "'+49 30", "-2": "'-2", "@SUM(A1)": "'@SUM(A1)", "\tx": "'\tx", "\rx": "'\rx",
		"": "", "member.added": "member.added", "a=b": "a=b", `=HYPERLINK("http://evil/")`: `'=HYPERLINK("http://evil/")`,
	} {
		if got := Cell(in); got != want {
			t.Errorf("Cell(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"-5": "-5", "1e3": "1e3", "-x": "'-x", "=1": "'=1"} {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNoRawCSVWriter guards SEC-03: a production file that creates a csv.Writer must neutralise its cells through
// this package (or the api's csvCell, which is Cell).
func TestNoRawCSVWriter(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "web" || d.Name() == "tracker" || strings.HasPrefix(d.Name(), ".")) && p != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s := string(b)
		if strings.Contains(s, "csv.NewWriter(") && !strings.Contains(s, "csvsafe.") && !strings.Contains(s, "csvCell(") {
			t.Errorf("%s writes CSV without csvsafe.Cell/Text (CSV injection, SEC-03)", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
