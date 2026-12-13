package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

type fakeOrders struct {
	known map[uint32][]string // site → order ids stored by visitor 1
	err   error
	calls int
}

func (f *fakeOrders) KnownOrders(_ context.Context, _, siteID uint32, ids []string) (map[string][]uint64, error) {
	f.calls++
	m := map[string][]uint64{}
	for _, k := range f.known[siteID] {
		for _, id := range ids {
			if k == id {
				m[id] = []uint64{1}
			}
		}
	}
	return m, f.err
}

func TestDedupOrders(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	order := func(site uint32, id string, at time.Duration) event.Raw {
		r := raw(site, 1, t0.Add(at), "https://shop.de/thanks")
		r.Type, r.Ecommerce = event.TypeOrder, &event.Ecommerce{OrderID: id, Revenue: 10}
		return r
	}
	pv := raw(1, 1, t0, "https://shop.de/")
	pv.Type = event.TypePageview
	batch := []event.Raw{pv, order(1, "old", time.Second), order(1, "new", 2*time.Second), order(1, "new", 3*time.Second),
		order(2, "old", 4*time.Second)} // same id on another site is another order

	w, store := &fakeWriter{}, &fakeOrders{known: map[uint32][]string{1: {"old"}}}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupOrders(store), batch); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range w.events {
		if e.Ecommerce != nil {
			got = append(got, e.Ecommerce.OrderID)
		}
	}
	if len(w.events) != 3 || len(got) != 2 || got[0] != "new" || got[1] != "old" || store.calls != 2 {
		t.Errorf("events %d, orders %v, lookups %d; want the page view, new (once) on site 1 and old on site 2", len(w.events), got, store.calls)
	}

	failing := &fakeOrders{err: errors.New("clickhouse down")}
	if err := handle(NewWorker(&fakeWriter{}, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupOrders(failing),
		[]event.Raw{order(1, "x", 0)}); err == nil {
		t.Error("a failed lookup must fail the batch")
	}
}

// Order ids come from unauthenticated hits: a visitor who sends an order id first must not suppress another
// visitor's order with that id, while the same visitor's reload is still dropped.
func TestDedupOrdersPerVisitor(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	order := func(vid uint64, id string) event.Raw {
		r := raw(1, vid, t0, "https://shop.de/thanks")
		r.Type, r.Ecommerce = event.TypeOrder, &event.Ecommerce{OrderID: id, Revenue: 10}
		return r
	}
	// "A-1" is stored by visitor 1 (the attacker who claimed it first).
	batch := []event.Raw{order(2, "A-1"), order(1, "A-1"), order(3, "B-2"), order(3, "B-2"), order(4, "B-2")}
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupOrders(&fakeOrders{known: map[uint32][]string{1: {"A-1"}}})
	if err := handle(wk, batch); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range w.events {
		got = append(got, fmt.Sprintf("%s/%d", e.Ecommerce.OrderID, e.VisitorID))
	}
	if want := []string{"A-1/2", "B-2/3", "B-2/4"}; !slices.Equal(got, want) {
		t.Errorf("kept orders %v, want %v", got, want)
	}
}

// An order re-sent in the next batch while the first batch is still being written (queue.Consume handles batch N+1
// before batch N's commit returns) must be dropped; once batch N failed, its redelivery writes the order again.
func TestDedupOrdersInFlight(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	order := func(id string) event.Raw {
		r := raw(1, 1, t0, "https://shop.de/thanks")
		r.Type, r.Ecommerce = event.TypeOrder, &event.Ecommerce{OrderID: id, Revenue: 10}
		return r
	}
	ctx := context.Background()
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupOrders(&fakeOrders{})
	commitN, err := wk.Handle(ctx, []event.Raw{order("x")})
	if err != nil {
		t.Fatal(err)
	}
	commitN1, err := wk.Handle(ctx, []event.Raw{order("x")}) // reload of the thank-you page, batch N not written yet
	if err != nil {
		t.Fatal(err)
	}
	if err := commitN(ctx); err != nil {
		t.Fatal(err)
	}
	if err := commitN1(ctx); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 1 {
		t.Fatalf("order written %d times, want once", len(w.events))
	}

	// Batch N fails: the order is released, so its redelivery is written.
	failing := &fakeWriter{err: errors.New("clickhouse down")}
	wk = NewWorker(failing, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupOrders(&fakeOrders{})
	writeAttempts = 1
	t.Cleanup(func() { writeAttempts = 3 })
	if err := handle(wk, []event.Raw{order("y")}); err == nil {
		t.Fatal("want the write error")
	}
	failing.err = nil
	if err := handle(wk, []event.Raw{order("y")}); err != nil || len(failing.events) != 1 {
		t.Fatalf("redelivered order after a failed write: err %v, %d events, want 1", err, len(failing.events))
	}
}

type fakeKnown struct {
	ids   map[uuid.UUID]bool
	calls int
}

func (f *fakeKnown) KnownEvents(_ context.Context, _, _ uint32, _, _ time.Time, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	f.calls++
	m := map[uuid.UUID]bool{}
	for _, id := range ids {
		if f.ids[id] {
			m[id] = true
		}
	}
	return m, nil
}

// A batch redelivered after its INSERT succeeded (lost ack) comes back regrouped with new events, so its insert token
// differs and ClickHouse would store it twice: the worker drops its events that are already stored, and looks only
// when something was redelivered.
func TestDedupRedeliveries(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	stored, fresh, again := raw(1, 1, t0, "https://shop.de/a"), raw(1, 2, t0, "https://shop.de/b"), raw(1, 3, t0, "https://shop.de/c")
	stored.Redelivered, again.Redelivered = true, true
	known := &fakeKnown{ids: map[uuid.UUID]bool{stored.EventID: true}}
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).DedupRedeliveries(known)
	if err := handle(wk, []event.Raw{stored, fresh, again}); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 2 || w.events[0].EventID == stored.EventID || w.events[1].EventID == stored.EventID || known.calls != 1 {
		t.Errorf("wrote %d events (lookups %d), want fresh and the unwritten redelivery", len(w.events), known.calls)
	}
	if err := handle(wk, []event.Raw{raw(1, 4, t0, "https://shop.de/d")}); err != nil || known.calls != 1 {
		t.Errorf("first deliveries must not be looked up: err %v, lookups %d", err, known.calls)
	}
	// An SDK resend after the queue's duplicate window is a first delivery with a known client event id.
	resent, newer := raw(1, 5, t0, "https://shop.de/e"), raw(1, 6, t0, "https://shop.de/f")
	resent.ClientEID, newer.ClientEID = true, true
	known.ids[resent.EventID] = true
	w.events = nil
	if err := handle(wk, []event.Raw{resent, newer}); err != nil || known.calls != 2 || len(w.events) != 1 || w.events[0].EventID != newer.EventID {
		t.Errorf("resent client event: err %v, lookups %d, wrote %d events, want only the new one", err, known.calls, len(w.events))
	}
}
