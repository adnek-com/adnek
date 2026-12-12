package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/nats-io/nats.go/jetstream"
)

// Event stream byte limit (ADNEK_QUEUE_MAX_BYTES). When the stream is full, publishes fail (the collector answers
// with an error) instead of dropping events that were already accepted. 10 GiB holds about 18M events at ~580 B
// (30 min of a 10k/s backlog, a day at M-tier average). The dead-letter stream gets a tenth of it.
const (
	DefaultMaxBytes = 10 << 30
	MinMaxBytes     = 512 << 20
)

// MaxBytes returns the event stream limit: configured when > 0, else DefaultMaxBytes, or with the embedded server
// (embeddedDir != "") the smaller of DefaultMaxBytes and half the free space at embeddedDir, at least MinMaxBytes.
func MaxBytes(configured int64, embeddedDir string, log *slog.Logger) (int64, error) {
	if embeddedDir == "" {
		if configured > 0 {
			return configured, nil
		}
		return DefaultMaxBytes, nil
	}
	if err := os.MkdirAll(embeddedDir, 0o750); err != nil {
		return 0, fmt.Errorf("queue: %w", err)
	}
	free, err := freeBytes(embeddedDir)
	if err != nil {
		log.Warn("queue: cannot read the free disk space, assuming enough", "dir", embeddedDir, "err", err)
		free = -1
	}
	if configured > 0 {
		if free >= 0 && configured+deadLetterBytes(configured) > free {
			log.Warn("queue: ADNEK_QUEUE_MAX_BYTES exceeds the free disk space; a full disk stops the queue",
				"max_bytes", configured, "free_bytes", free, "dir", embeddedDir)
		}
		return configured, nil
	}
	n, err := sizeFor(free)
	if err != nil {
		return 0, fmt.Errorf("queue: %w in %s: free disk space, move ADNEK_NATS_DATA_DIR to a larger volume, or set ADNEK_QUEUE_MAX_BYTES (bytes) to a smaller buffer", err, embeddedDir)
	}
	log.Info("queue: event buffer sized from the free disk space (set ADNEK_QUEUE_MAX_BYTES to override)",
		"max_bytes", n, "dead_letter_max_bytes", deadLetterBytes(n), "free_bytes", free, "dir", embeddedDir)
	return n, nil
}

// sizeFor is the automatic limit for free bytes on the disk (< 0: unknown): half of it, at most DefaultMaxBytes,
// rounded down to MiB; an error below MinMaxBytes.
func sizeFor(free int64) (int64, error) {
	if free < 0 {
		return DefaultMaxBytes, nil
	}
	n := min(DefaultMaxBytes, free/2) &^ (1<<20 - 1)
	if n < MinMaxBytes {
		return 0, fmt.Errorf("only %d MiB free disk space, the event queue needs at least %d MiB", free>>20, 2*MinMaxBytes>>20)
	}
	return n, nil
}

// deadLetterBytes is the dead-letter stream limit for an event stream limit.
func deadLetterBytes(maxBytes int64) int64 { return max(maxBytes/10, 1<<20) }

// keepLimit returns want, or the stream's current limit when the stream already holds more than want bytes: a
// smaller limit would reject every publish until the backlog drains (event stream) or drop the oldest messages
// (dead letters). The next start tries again.
func keepLimit(ctx context.Context, js jetstream.JetStream, name string, want int64, log *slog.Logger) (int64, error) {
	s, err := js.Stream(ctx, name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return want, nil
	}
	if err != nil {
		return 0, err
	}
	info := s.CachedInfo()
	if info.State.Bytes <= uint64(want) || info.Config.MaxBytes == want { //nolint:gosec // want > 0
		return want, nil
	}
	log.Warn("queue: limit not lowered, the stream holds more than the new limit; it applies once the stream drains",
		"stream", name, "bytes", info.State.Bytes, "limit", info.Config.MaxBytes, "wanted", want)
	return info.Config.MaxBytes, nil
}
