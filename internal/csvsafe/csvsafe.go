// Package csvsafe neutralises spreadsheet formulas (CSV injection) in CSV and TSV cells. Every CSV/TSV file that
// carries tracked data (page titles, URLs, referrers, campaign names: anything a website visitor can send) writes
// its text cells through Cell; a test in this package fails when a csv.Writer appears in a file that does not.
package csvsafe

import (
	"strconv"
	"strings"
)

// Cell prefixes cells starting with = + - @, tab or CR with a ' so a spreadsheet shows them as text.
func Cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// Text is Cell for mixed columns: a value that parses as a number (like -5) stays a number.
func Text(s string) string {
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return s
	}
	return Cell(s)
}
