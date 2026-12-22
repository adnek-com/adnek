package safe

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestCallRecoversPanic(t *testing.T) {
	err := Call(func() error { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "panic: boom") {
		t.Fatalf("Call = %v, want the panic as an error", err)
	}
	want := errors.New("plain")
	if err := Call(func() error { return want }); err != want {
		t.Fatalf("Call = %v, want %v", err, want)
	}
}

// A panicking run does not end the loop: the next tick runs again.
func TestEverySurvivesPanic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runs := 0
	Every(ctx, 0, time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", func(context.Context) error {
		runs++
		if runs == 3 {
			cancel()
		}
		panic("boom")
	})
	if runs != 3 {
		t.Fatalf("runs = %d, want 3", runs)
	}
}
