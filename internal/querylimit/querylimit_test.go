package querylimit

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
)

// blockingRunner holds every query until release is closed and records the peak concurrency.
type blockingRunner struct {
	release      chan struct{}
	running, max atomic.Int32
}

func (b *blockingRunner) Run(context.Context, semantic.Scope, semantic.Query) (*semantic.Result, error) {
	n := b.running.Add(1)
	for m := b.max.Load(); n > m && !b.max.CompareAndSwap(m, n); m = b.max.Load() {
	}
	<-b.release
	b.running.Add(-1)
	return &semantic.Result{}, nil
}

// One org gets at most n queries at once; the rest queue briefly, then get ErrBusy; other orgs are unaffected (M3).
func TestLimiterPerOrg(t *testing.T) {
	b := &blockingRunner{release: make(chan struct{})}
	r := New(2, 50*time.Millisecond).Runner(b)
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for range 10 {
		wg.Go(func() {
			_, err := r.Run(t.Context(), semantic.Scope{OrgID: 1}, semantic.Query{})
			errs <- err
		})
	}
	time.Sleep(200 * time.Millisecond) // queued ones time out after 50 ms
	// Another org still gets a slot right away.
	other := make(chan error, 1)
	go func() { _, err := r.Run(t.Context(), semantic.Scope{OrgID: 2}, semantic.Query{}); other <- err }()
	time.Sleep(20 * time.Millisecond)
	close(b.release)
	wg.Wait()
	if err := <-other; err != nil {
		t.Fatalf("other org: %v", err)
	}
	close(errs)
	ok, busy := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrBusy):
			busy++
		default:
			t.Fatalf("unexpected error %v", err)
		}
	}
	if ok != 2 || busy != 8 {
		t.Errorf("ok %d busy %d, want 2 and 8", ok, busy)
	}
	if m := b.max.Load(); m != 3 { // 2 of org 1 + 1 of org 2
		t.Errorf("peak concurrency %d, want 3", m)
	}
	l := r.(limitedRunner).l
	if len(l.orgs) != 0 {
		t.Errorf("%d orgs left in the map, want 0", len(l.orgs))
	}
}

// One page of the UI fires ~20 queries at once (Overview: figures, chart, tables, sidebar); with the default
// limit of 4 they all queue and none is refused.
func TestLimiterPageBurst(t *testing.T) {
	l := New(4, 2*time.Second)
	var wg sync.WaitGroup
	var busy atomic.Int32
	for range 24 {
		wg.Go(func() {
			rel, err := l.Acquire(t.Context(), 1)
			if err != nil {
				busy.Add(1)
				return
			}
			time.Sleep(10 * time.Millisecond)
			rel()
		})
	}
	wg.Wait()
	if n := busy.Load(); n != 0 {
		t.Errorf("%d of 24 queries refused, want 0", n)
	}
}

// A queued query gets the slot a finished one frees.
func TestLimiterQueue(t *testing.T) {
	l := New(1, time.Second)
	rel, err := l.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(20 * time.Millisecond); rel() }()
	rel2, err := l.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatalf("queued acquire: %v", err)
	}
	rel2()
	if New(0, time.Second) != nil {
		t.Error("0 must disable the limiter")
	}
	var off *Limiter
	if _, err := Org(off, func(context.Context, uint32, uint32, time.Time) (*semantic.Realtime, error) {
		return &semantic.Realtime{}, nil
	})(t.Context(), 1, 1, time.Now()); err != nil {
		t.Errorf("disabled limiter: %v", err)
	}
}

// The global cap bounds all orgs together; a per-org limiter under it (or none) still respects it.
func TestLimiterGlobal(t *testing.T) {
	g := New(2, 30*time.Millisecond)
	l := New(5, 30*time.Millisecond).Within(g)
	r1, err := l.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := l.Acquire(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(t.Context(), 3); !errors.Is(err, ErrBusy) {
		t.Fatalf("third org past the global cap: %v, want ErrBusy", err)
	}
	if len(l.orgs) != 2 { // the rejected org gave its own slot back
		t.Errorf("%d orgs in the map, want 2", len(l.orgs))
	}
	r1()
	only := (*Limiter)(nil).Within(g) // no per-org cap, global only
	r3, err := only.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatalf("freed global slot: %v", err)
	}
	r2()
	r3()
	if len(g.orgs) != 0 || len(l.orgs) != 0 {
		t.Errorf("slots leaked: global %d, per-org %d", len(g.orgs), len(l.orgs))
	}
}

// Org, Scope and ScopeWith take the org's slot around the report: with the only slot held, each answers ErrBusy
// without running it, and runs it once the slot is free (ARCH-8).
func TestWrappersTakeSlot(t *testing.T) {
	l := New(1, 20*time.Millisecond)
	ran := 0
	org := Org(l, func(context.Context, uint32, uint32, string) (int, error) { ran++; return 1, nil })
	scope := Scope(l, func(context.Context, semantic.Scope, string) (int, error) { ran++; return 1, nil })
	with := ScopeWith(l, func(context.Context, semantic.Scope, int, string) (int, error) { ran++; return 1, nil })
	calls := func() []error {
		_, e1 := org(t.Context(), 1, 2, "q")
		_, e2 := scope(t.Context(), semantic.Scope{OrgID: 1}, "q")
		_, e3 := with(t.Context(), semantic.Scope{OrgID: 1}, 0, "q")
		return []error{e1, e2, e3}
	}
	release, err := l.Acquire(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range calls() {
		if !errors.Is(err, ErrBusy) {
			t.Errorf("slot held: %v, want ErrBusy", err)
		}
	}
	release()
	for _, err := range calls() {
		if err != nil {
			t.Error(err)
		}
	}
	if ran != 3 {
		t.Errorf("ran %d reports, want 3", ran)
	}
}
