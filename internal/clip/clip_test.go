package clip

import (
	"testing"
	"unicode/utf8"
)

func TestClip(t *testing.T) {
	for _, tt := range []struct {
		in    string
		n     int
		bytes string
		runes string
	}{
		{in: "abc", n: 5, bytes: "abc", runes: "abc"},
		{in: "aé", n: 2, bytes: "a", runes: "aé"},
		{in: "ééé", n: 3, bytes: "é", runes: "ééé"},
		{in: "ééé", n: 2, bytes: "é", runes: "éé"},
		{in: "x", n: 0, bytes: "", runes: ""},
	} {
		if got := Bytes(tt.in, tt.n); got != tt.bytes || !utf8.ValidString(got) {
			t.Errorf("Bytes(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.bytes)
		}
		if got := Runes(tt.in, tt.n); got != tt.runes {
			t.Errorf("Runes(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.runes)
		}
	}
}
