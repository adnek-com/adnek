package tracker

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestScript(t *testing.T) {
	want, err := os.ReadFile("dist/adnek.js")
	if errors.Is(err, fs.ErrNotExist) {
		if got := Script(); got != nil {
			t.Fatalf("Script() = %d bytes, want nil when dist/adnek.js is missing", len(got))
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := Script(); !bytes.Equal(got, want) {
		t.Fatalf("Script() = %d bytes, want %d bytes from dist/adnek.js", len(got), len(want))
	}
}
