package queue

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/adnek-com/adnek/internal/event"
)

func TestSizeFor(t *testing.T) {
	for _, tc := range []struct {
		free, want int64
	}{
		{-1, DefaultMaxBytes},        // unknown
		{100 << 30, DefaultMaxBytes}, // plenty: capped
		{20 << 30, DefaultMaxBytes},
		{8<<30 + 12345, 4 << 30}, // half, rounded down to MiB
		{1 << 30, MinMaxBytes},   // the floor fits exactly
	} {
		if got, err := sizeFor(tc.free); err != nil || got != tc.want {
			t.Errorf("sizeFor(%d) = %d, %v; want %d", tc.free, got, err, tc.want)
		}
	}
	if _, err := sizeFor(1<<30 - 1); err == nil || !strings.Contains(err.Error(), "1024 MiB") {
		t.Errorf("below the floor: err = %v", err)
	}
	if n, err := MaxBytes(3<<20, "", nil); err != nil || n != 3<<20 { // external NATS: as configured
		t.Errorf("MaxBytes = %d, %v", n, err)
	}
	if n, _ := MaxBytes(0, "", nil); n != DefaultMaxBytes {
		t.Errorf("MaxBytes default = %d", n)
	}
	if n, err := MaxBytes(0, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil || n < MinMaxBytes || n > DefaultMaxBytes {
		t.Errorf("MaxBytes embedded = %d, %v", n, err)
	}
}

// A small limit is applied; a full stream rejects publishes; a limit below what the stream holds is not applied,
// and nothing is deleted.
func TestStreamLimit(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	inproc, shutdown, err := StartEmbedded(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown()
	nc, js, err := Connect("", log, inproc)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	info := func(name string) *jetstream.StreamInfo {
		s, err := js.Stream(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return s.CachedInfo()
	}
	const limit = 64 << 10
	if err := EnsureStream(ctx, js, 1, time.Hour, limit, log); err != nil {
		t.Fatal(err)
	}
	if got := info(StreamName).Config.MaxBytes; got != limit {
		t.Fatalf("MaxBytes = %d, want %d", got, limit)
	}
	if got := info(DeadLetterStream).Config.MaxBytes; got != deadLetterBytes(limit) {
		t.Fatalf("dead letters MaxBytes = %d", got)
	}
	pub := NewPublisher(js)
	full := false
	for range 1000 {
		if err := pub.Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1, Type: event.TypePageview, URL: "https://a.example/" + strings.Repeat("x", 500)}); err != nil {
			full = true
			break
		}
	}
	if !full {
		t.Fatal("a full stream accepted every publish")
	}
	held := info(StreamName).State.Msgs

	// Shrinking below the backlog keeps the old limit and the messages.
	if err := EnsureStream(ctx, js, 1, time.Hour, limit/4, log); err != nil {
		t.Fatal(err)
	}
	if got := info(StreamName); got.Config.MaxBytes != limit || got.State.Msgs != held {
		t.Fatalf("after shrinking: MaxBytes = %d, msgs = %d; want %d, %d", got.Config.MaxBytes, got.State.Msgs, limit, held)
	}
	// Growing applies.
	if err := EnsureStream(ctx, js, 1, time.Hour, 2*limit, log); err != nil {
		t.Fatal(err)
	}
	if got := info(StreamName).Config.MaxBytes; got != 2*limit {
		t.Fatalf("after growing: MaxBytes = %d", got)
	}
	if err := pub.Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1}); err != nil {
		t.Fatalf("publish after growing: %v", err)
	}
}
