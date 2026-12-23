package queue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	dto "github.com/prometheus/client_model/go"

	"github.com/adnek-com/adnek/internal/event"
)

// A message that makes every batch fail is handled alone after maxDeliver deliveries; the events batched with it are
// still written (L6). It is not dropped: after failing alone aloneTries times while other commits succeed it moves to
// the dead-letter stream, and ReplayDeadLetters puts it back, marked as redelivered, so it is written once the cause
// is gone. A message that fails alone only once (an intermittent error) is written on its next try.
func TestPoisonMessageDeadLettered(t *testing.T) {
	oldMax, oldAlone := maxDeliver, aloneTries
	maxDeliver, aloneTries = 2, 1
	t.Cleanup(func() { maxDeliver, aloneTries = oldMax, oldAlone })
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	poison := event.Raw{EventID: uuid.New(), SiteID: 1, Type: "poison"}
	flaky := event.Raw{EventID: uuid.New(), SiteID: 1, Type: "flaky"} // fails in batches and once alone, then works
	good := []event.Raw{{EventID: uuid.New(), SiteID: 1}, {EventID: uuid.New(), SiteID: 1}}
	for _, ev := range append(good, poison, flaky) {
		if err := NewPublisher(js).Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu         sync.Mutex
		seen       = map[uuid.UUID]int{}
		redeliv    = map[uuid.UUID]bool{}
		flakyAlone int
		fixed      bool
	)
	h := func(_ context.Context, batch []event.Raw) error {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range batch {
			if r.Type == "poison" && !fixed {
				return errors.New("insert rejected")
			}
			if r.Type == "flaky" && (len(batch) > 1 || flakyAlone == 0) {
				if len(batch) == 1 {
					flakyAlone++
				}
				return errors.New("TOO_MANY_PARTS")
			}
		}
		for _, r := range batch {
			seen[r.EventID]++
			redeliv[r.EventID] = r.Redelivered
		}
		return nil
	}
	before := poisoned()
	consume := func() {
		cctx, ccancel := context.WithCancel(ctx)
		errc := make(chan error, 1)
		go func() { errc <- Consume(cctx, js, "test", 10, 100*time.Millisecond, oneStep(h), log) }()
		waitMsgs(ctx, t, js, 0)
		ccancel()
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
	consume() // poison dead-lettered, the others acked
	mu.Lock()
	if seen[good[0].EventID] != 1 || seen[good[1].EventID] != 1 || seen[flaky.EventID] != 1 || seen[poison.EventID] != 0 {
		t.Errorf("written %v, want the good and the flaky event once each", seen)
	}
	fixed = true
	mu.Unlock()
	if d := poisoned() - before; d != 1 {
		t.Errorf("poison counter +%v, want +1", d)
	}
	if n, err := DeadLetters(ctx, js); err != nil || n != 1 {
		t.Fatalf("dead letters = %d, %v; want 1", n, err)
	}
	if n, err := ReplayDeadLetters(ctx, js); err != nil || n != 1 {
		t.Fatalf("replayed %d, %v; want 1", n, err)
	}
	if n, _ := DeadLetters(ctx, js); n != 0 {
		t.Errorf("dead letters after replay = %d, want 0", n)
	}
	consume()
	mu.Lock()
	defer mu.Unlock()
	if seen[poison.EventID] != 1 || !redeliv[poison.EventID] {
		t.Errorf("replayed poison written %d times (redelivered %v), want once, marked redelivered", seen[poison.EventID], redeliv[poison.EventID])
	}
}

func poisoned() float64 {
	var m dto.Metric
	_ = poisonTotal.Write(&m)
	return m.GetCounter().GetValue()
}

// startQueue runs an embedded server with the event stream and returns its JetStream context.
func startQueue(t *testing.T, ctx context.Context) jetstream.JetStream {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	inproc, shutdown, err := StartEmbedded(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(shutdown)
	nc, js, err := Connect("", log, inproc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	return js
}

// While commits fail (an outage), a fetch of suspects runs only one of them alone instead of every one; after
// recovery they are written as one group, not one row at a time (ARCH-1).
func TestSuspectsDuringOutage(t *testing.T) {
	oldMax := maxDeliver
	maxDeliver = 1
	t.Cleanup(func() { maxDeliver = oldMax })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	js := startQueue(t, ctx)
	for range 20 {
		if err := NewPublisher(js).Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1}); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu    sync.Mutex
		down  = true
		alone int
		seen  = map[uuid.UUID]int{}
	)
	h := func(_ context.Context, batch []event.Raw) error {
		mu.Lock()
		defer mu.Unlock()
		if len(batch) == 1 {
			alone++
		}
		if down {
			return errors.New("clickhouse unavailable")
		}
		for _, r := range batch {
			seen[r.EventID]++
		}
		return nil
	}
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		errc <- Consume(cctx, js, "test", 50, 100*time.Millisecond, oneStep(h), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	time.Sleep(2500 * time.Millisecond) // first delivery fails as a batch, the second (after 1 s) as suspects
	mu.Lock()
	if alone > 3 {
		t.Errorf("%d suspects ran alone during the outage, want at most one per fetch", alone)
	}
	down, alone = false, 0
	mu.Unlock()
	waitMsgs(ctx, t, js, 0)
	ccancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 20 || alone > 2 {
		t.Errorf("after recovery: %d events written, %d alone; want 20, written as a group", len(seen), alone)
	}
}

// A panic while handling a batch fails the batch like an error: the worker keeps running, the other events are
// written and the panicking event ends in the dead letters (ARCH-2).
func TestPanicIsPoison(t *testing.T) {
	oldMax, oldAlone := maxDeliver, aloneTries
	maxDeliver, aloneTries = 1, 1
	t.Cleanup(func() { maxDeliver, aloneTries = oldMax, oldAlone })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	js := startQueue(t, ctx)
	good := event.Raw{EventID: uuid.New(), SiteID: 1}
	for _, ev := range []event.Raw{good, {EventID: uuid.New(), SiteID: 1, Type: "panic"}} {
		if err := NewPublisher(js).Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu   sync.Mutex
		seen = map[uuid.UUID]int{}
	)
	h := func(_ context.Context, batch []event.Raw) error {
		for _, r := range batch {
			if r.Type == "panic" {
				panic("bad event")
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for _, r := range batch {
			seen[r.EventID]++
		}
		return nil
	}
	before := poisoned()
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		errc <- Consume(cctx, js, "test", 10, 100*time.Millisecond, oneStep(h), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	waitMsgs(ctx, t, js, 0)
	ccancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if seen[good.EventID] != 1 || poisoned()-before != 1 {
		t.Errorf("good written %d times, poison +%v; want 1 and +1", seen[good.EventID], poisoned()-before)
	}
}

// A dead letter replayed maxReplays times stays in the dead letters instead of returning at every start, and two
// workers replaying at once publish it only once (ARCH-3).
func TestReplayLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	js := startQueue(t, ctx)
	for _, replays := range []string{"", strconv.Itoa(maxReplays)} {
		msg := nats.NewMsg(deadLetterPrefix + ".1")
		msg.Data = []byte(`{}`)
		if replays != "" {
			msg.Header.Set(replayHeader, replays)
		}
		if _, err := js.PublishMsg(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := ReplayDeadLetters(ctx, js); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	waitMsgs(ctx, t, js, 1)
	list, err := ListDeadLetters(ctx, js)
	if err != nil || len(list) != 1 || list[0].Replays != maxReplays {
		t.Fatalf("dead letters = %+v, %v; want only the one at the limit", list, err)
	}
	if n, err := PurgeDeadLetters(ctx, js); err != nil || n != 1 {
		t.Fatalf("purged %d, %v; want 1", n, err)
	}
}

// A poison message at the end of many suspects is isolated by bisecting the failing group: the good suspects are all
// written in the same fetch with about 2*log2(n) runs, instead of a few alone per fetch while the rest wait (ARCH-1).
func TestPoisonDeepAmongSuspects(t *testing.T) {
	oldMax, oldAlone := maxDeliver, aloneTries
	maxDeliver, aloneTries = 1, 1
	t.Cleanup(func() { maxDeliver, aloneTries = oldMax, oldAlone })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	js := startQueue(t, ctx)
	const n = 64
	for i := range n {
		ev := event.Raw{EventID: uuid.New(), SiteID: 1}
		if i == n-1 {
			ev.Type = "poison"
		}
		if err := NewPublisher(js).Publish(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	var (
		mu       sync.Mutex
		runs     int
		runsGood int // runs until every good event was written
		seen     = map[uuid.UUID]int{}
	)
	h := func(_ context.Context, batch []event.Raw) error {
		mu.Lock()
		defer mu.Unlock()
		runs++
		for _, r := range batch {
			if r.Type == "poison" {
				return errors.New("insert rejected")
			}
		}
		for _, r := range batch {
			seen[r.EventID]++
		}
		if len(seen) == n-1 && runsGood == 0 {
			runsGood = runs
		}
		return nil
	}
	before := poisoned()
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		errc <- Consume(cctx, js, "test", 100, 100*time.Millisecond, oneStep(h), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	waitMsgs(ctx, t, js, 0)
	ccancel()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	for id, c := range seen {
		if c != 1 {
			t.Errorf("event %s written %d times, want once", id, c)
		}
	}
	// One failed batch, one probe, then the group and its halves down to the poison: 2*log2(64)+1 runs, plus up to two
	// for a loaded machine whose first fetch returns only part of the stream (still far from 63 alone-runs).
	const most = 2 + 2*6 + 1 + 2
	if len(seen) != n-1 || runsGood == 0 || runsGood > most {
		t.Errorf("%d of %d good events written after %d runs; want all, within %d runs", len(seen), n-1, runsGood, most)
	}
	if d := poisoned() - before; d != 1 {
		t.Errorf("poison counter +%v, want +1", d)
	}
}

// On shutdown a commit that hangs (a stuck ClickHouse) is cancelled finalSettle after ctx instead of running for
// handlerTimeout, so the worker stops within the pod's grace period (ARCH-14).
func TestShutdownCancelsHangingCommit(t *testing.T) {
	old := finalSettle
	finalSettle = 200 * time.Millisecond
	t.Cleanup(func() { finalSettle = old })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	js := startQueue(t, ctx)
	if err := NewPublisher(js).Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var once sync.Once
	h := func(hctx context.Context, _ []event.Raw) error {
		once.Do(func() { close(started) })
		<-hctx.Done()
		return hctx.Err()
	}
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		errc <- Consume(cctx, js, "test", 10, 100*time.Millisecond, oneStep(h), slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	<-started
	ccancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Consume still running 5s after shutdown; the hanging commit was not cancelled")
	}
}
