// Package clip shortens strings without breaking UTF-8: a cut inside a multi-byte character would produce invalid
// UTF-8, which PostgreSQL rejects.
package clip

import "unicode/utf8"

// Bytes returns s cut to at most n bytes, ending on a character boundary.
func Bytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// Runes returns s cut to at most n characters.
func Runes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}
