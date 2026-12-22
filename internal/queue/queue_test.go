package queue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/adnek-com/adnek/internal/event"
)

// oneStep runs h as the commit of a Handler (so an error comes from the pipelined step).
func oneStep(h func(context.Context, []event.Raw) error) Handler {
	return func(_ context.Context, batch []event.Raw) (func(context.Context) error, error) {
		return func(ctx context.Context) error { return h(ctx, batch) }, nil
	}
}

func TestRoundTrip(t *testing.T) {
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
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}

	pub := NewPublisher(js)
	a := event.Raw{EventID: uuid.New(), SiteID: 1, Type: event.TypePageview, URL: "https://a.example/"}
	b := event.Raw{EventID: uuid.New(), SiteID: 2, Type: event.TypePageview, URL: "https://b.example/"}
	for _, ev := range []event.Raw{a, a, b} { // a twice: deduplicated by msg id
		if err := pub.Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	// An undecodable message must be terminated, not block the consumer.
	if _, err := js.Publish(ctx, SubjectPrefix+".1", []byte("{not json")); err != nil {
		t.Fatal(err)
	}

	var (
		mu    sync.Mutex
		calls int
		seen  = map[uuid.UUID]int{}
	)
	done := make(chan struct{})
	h := func(_ context.Context, batch []event.Raw) error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return errors.New("transient") // must be redelivered
		}
		for _, r := range batch {
			seen[r.EventID]++
		}
		if seen[a.EventID] >= 1 && seen[b.EventID] >= 1 {
			select {
			case <-done:
			default:
				close(done)
			}
		}
		return nil
	}

	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- Consume(cctx, js, "test", 10, 200*time.Millisecond, oneStep(h), log) }()

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("events not delivered after handler error")
	}
	ccancel()
	if err := <-errc; err != nil {
		t.Fatalf("Consume returned %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if seen[a.EventID] != 1 || seen[b.EventID] != 1 {
		t.Fatalf("want each event exactly once after redelivery, got %v", seen)
	}
	if calls < 2 {
		t.Fatalf("handler calls = %d, want >= 2", calls)
	}
	waitMsgs(ctx, t, js, 0) // work queue: acked (and terminated) messages are deleted
}

// waitMsgs waits until the event stream holds want messages (acks are applied asynchronously).
func waitMsgs(ctx context.Context, t *testing.T, js jetstream.JetStream, want uint64) {
	t.Helper()
	for {
		s, err := js.Stream(ctx, StreamName)
		if err != nil {
			t.Fatal(err)
		}
		if s.CachedInfo().State.Msgs == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("stream holds %d messages, want %d", s.CachedInfo().State.Msgs, want)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// A stream created with limits retention (older versions) is kept while it holds unacked messages and
// re-created as a work queue once they are acked.
func TestMigrateRetention(t *testing.T) {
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

	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: StreamName, Subjects: []string{SubjectPrefix + ".>"},
		Storage: jetstream.FileStorage, MaxAge: 72 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	pub := NewPublisher(js)
	first, second := event.Raw{EventID: uuid.New(), SiteID: 1}, event.Raw{EventID: uuid.New(), SiteID: 1}
	for _, ev := range []event.Raw{first, second} {
		if err := pub.Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	cons, err := js.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{Durable: "w", AckPolicy: jetstream.AckExplicitPolicy})
	if err != nil {
		t.Fatal(err)
	}
	m, err := cons.Next(jetstream.FetchMaxWait(5 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DoubleAck(ctx); err != nil {
		t.Fatal(err)
	}

	retention := func() jetstream.RetentionPolicy {
		s, err := js.Stream(ctx, StreamName)
		if err != nil {
			t.Fatal(err)
		}
		return s.CachedInfo().Config.Retention
	}
	// A crash mid-migration left the stream paused: EnsureStream must resume it even while keeping it.
	if _, err := js.UpdateStream(ctx, jetstream.StreamConfig{Name: StreamName, Subjects: []string{pausedSubjects},
		Storage: jetstream.FileStorage, MaxAge: 72 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	if r := retention(); r != jetstream.LimitsPolicy {
		t.Fatalf("retention = %v with an unacked message, want limits (kept)", r)
	}
	waitMsgs(ctx, t, js, 2)
	if err := pub.Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 2}); err != nil { // subjects were restored
		t.Fatal(err)
	}

	for range 2 {
		m, err := cons.Next(jetstream.FetchMaxWait(5 * time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err := m.DoubleAck(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	if r := retention(); r != jetstream.WorkQueuePolicy {
		t.Fatalf("retention = %v after draining, want work queue", r)
	}
	waitMsgs(ctx, t, js, 0)
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil { // idempotent
		t.Fatal(err)
	}
}

func TestBackoff(t *testing.T) {
	for _, tc := range []struct {
		attempt uint64
		want    time.Duration
	}{{1, time.Second}, {2, 2 * time.Second}, {4, 8 * time.Second}, {7, time.Minute}, {100, time.Minute}} {
		if got := backoff(tc.attempt); got != tc.want {
			t.Errorf("backoff(%d) = %v, want %v", tc.attempt, got, tc.want)
		}
	}
}

// A deleted durable consumer must be re-created instead of the loop spinning on status replies.
func TestConsumerRecreatedAfterDelete(t *testing.T) {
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
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}

	got := make(chan uuid.UUID, 10)
	h := func(_ context.Context, batch []event.Raw) error {
		for _, r := range batch {
			got <- r.EventID
		}
		return nil
	}
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- Consume(cctx, js, "recreate", 10, 200*time.Millisecond, oneStep(h), log) }()

	pub := NewPublisher(js)
	first := event.Raw{EventID: uuid.New(), SiteID: 1}
	if err := pub.Publish(ctx, first); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-ctx.Done():
		t.Fatal("first event not delivered")
	}
	if err := js.DeleteConsumer(ctx, StreamName, "recreate"); err != nil {
		t.Fatal(err)
	}
	second := event.Raw{EventID: uuid.New(), SiteID: 1}
	if err := pub.Publish(ctx, second); err != nil {
		t.Fatal(err)
	}
	// The re-created consumer replays the stream from the start (at-least-once), so skip the first event.
	for id := uuid.Nil; id != second.EventID; {
		select {
		case id = <-got:
		case <-ctx.Done():
			t.Fatal("event not delivered after consumer deletion")
		}
	}
	ccancel()
	if err := <-errc; err != nil {
		t.Fatalf("Consume returned %v", err)
	}
}

// A shutdown that cancels ctx while the consumer is being created is a clean stop, not an error.
func TestConsumeCanceledDuringCreate(t *testing.T) {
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
	if err := EnsureStream(t.Context(), js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // CreateOrUpdateConsumer fails with context.Canceled
	if err := Consume(ctx, js, "canceled", 10, time.Second, oneStep(func(context.Context, []event.Raw) error { return nil }), log); err != nil {
		t.Fatalf("Consume returned %v, want nil after shutdown", err)
	}
}

// Handlers run in delivery order and commits one at a time in the same order, while the next batch is
// handled during a commit.
func TestPipeline(t *testing.T) {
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
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	pub := NewPublisher(js)
	var want []uuid.UUID
	for range 30 {
		ev := event.Raw{EventID: uuid.New(), SiteID: 1}
		want = append(want, ev.EventID)
		if err := pub.Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	var (
		mu                 sync.Mutex
		handled, committed []uuid.UUID
		committing         bool
		overlapped         bool // a batch was handled while a commit ran
	)
	done := make(chan struct{})
	h := func(_ context.Context, batch []event.Raw) (func(context.Context) error, error) {
		mu.Lock()
		overlapped = overlapped || committing
		for _, r := range batch {
			handled = append(handled, r.EventID)
		}
		mu.Unlock()
		return func(context.Context) error {
			mu.Lock()
			if committing {
				t.Error("two commits at once")
			}
			committing = true
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			committing = false
			for _, r := range batch {
				committed = append(committed, r.EventID)
			}
			if len(committed) == len(want) {
				close(done)
			}
			return nil
		}, nil
	}
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() { errc <- Consume(cctx, js, "pipe", 10, 200*time.Millisecond, h, log) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("not all events committed")
	}
	ccancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(handled, want) || !slices.Equal(committed, want) || !overlapped {
		t.Errorf("handled in order %v, committed in order %v, overlapped %v", slices.Equal(handled, want), slices.Equal(committed, want), overlapped)
	}
	waitMsgs(ctx, t, js, 0)
}

// A batch is bounded by size, not only by count: large messages (recording parts) arrive in several smaller batches.
func TestFetchMaxBytes(t *testing.T) {
	defer func(n int) { fetchMaxBytes = n }(fetchMaxBytes)
	fetchMaxBytes = 10_000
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
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	pub := NewPublisher(js)
	pad := strings.Repeat("x", 4000)
	for range 10 {
		if err := pub.Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1, Type: event.TypePageview, URL: "https://a.example/" + pad}); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu      sync.Mutex
		got, mx int
	)
	done := make(chan struct{})
	h := func(_ context.Context, batch []event.Raw) error {
		mu.Lock()
		defer mu.Unlock()
		got, mx = got+len(batch), max(mx, len(batch))
		if got == 10 {
			close(done)
		}
		return nil
	}
	cctx, ccancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = Consume(cctx, js, "test", 100, 200*time.Millisecond, oneStep(h), log)
	}()
	// Stop the consumer before the deferred restore of fetchMaxBytes, which it reads on every fetch.
	defer func() { ccancel(); <-stopped }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("events not delivered")
	}
	mu.Lock()
	defer mu.Unlock()
	if mx > 2 {
		t.Fatalf("largest batch %d messages of ~4 KB, want <= 2 under a 10 KB cap", mx)
	}
}
