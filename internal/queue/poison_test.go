package queue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
	url, shutdown, err := StartEmbedded(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown()
	nc, js, err := Connect(url, log)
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
