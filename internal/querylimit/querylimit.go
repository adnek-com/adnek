// Package querylimit caps the analytics queries one organization runs at once, so a single tenant (or one
// LLM-driven MCP client) cannot occupy ClickHouse for everyone, and optionally all queries of the process together.
// It wraps the semantic engine; REST and MCP map ErrBusy to 429 with Retry-After.
package querylimit

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/semantic"
)

// ErrBusy means the organization (or the whole process) already runs its maximum of queries and the wait for a
// slot timed out.
var ErrBusy = errors.New("too many concurrent analytics queries; retry in a few seconds")

// RetryAfter is the Retry-After value (seconds) to send with ErrBusy.
const RetryAfter = "2"

var rejectedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_query_rejected_total",
	Help: "Analytics queries rejected because their organization or the process was at its concurrency limit.",
})

// maxQueued is how many queries of one org may wait for a slot (each at most the limiter's wait). One page of the
// UI fires ~20 queries at once (Overview: figures, chart, tables, sidebar); fewer refused part of every page with
// 429. A waiting query is a parked goroutine, so the cost is small.
const maxQueued = 30

// Limiter admits at most n queries per org at a time; up to maxQueued more wait at most wait for a slot. Under a
// global limiter (Within) every query also needs one of its slots.
type Limiter struct {
	n      int // 0: no per-org cap, only the global one
	wait   time.Duration
	global *Limiter // cross-org cap, used with one shared key; nil = none

	mu   sync.Mutex
	orgs map[uint32]*org
}

type org struct {
	slots chan struct{} // buffered n: one token per running query
	refs  int           // running + waiting; the org is dropped at 0 (guarded by Limiter.mu)
}

// New returns a Limiter of n concurrent queries per org; n <= 0 disables it (nil, all methods pass through).
func New(n int, wait time.Duration) *Limiter {
	if n <= 0 {
		return nil
	}
	return &Limiter{n: n, wait: wait, orgs: map[uint32]*org{}}
}

// Within puts l under the cross-org cap g (a Limiter from New, used with one shared key) and returns it: a query
// then needs a slot of its org and one of g. g == nil returns l; l == nil (no per-org cap) still gets g.
func (l *Limiter) Within(g *Limiter) *Limiter {
	if g == nil {
		return l
	}
	if l == nil {
		l = &Limiter{orgs: map[uint32]*org{}}
	}
	l.global = g
	return l
}

// Acquire takes a slot of orgID and one of the global cap, waiting at most the limiter's wait for each (or until
// ctx ends). Call release once done.
func (l *Limiter) Acquire(ctx context.Context, orgID uint32) (release func(), err error) {
	if l == nil {
		return func() {}, nil
	}
	own := func() {}
	if l.n > 0 {
		if own, err = l.acquire(ctx, orgID); err != nil {
			return nil, err
		}
	}
	if l.global == nil {
		return own, nil
	}
	// The org slot first: an org at its own limit never holds global slots while it waits.
	g, err := l.global.Acquire(ctx, 0)
	if err != nil {
		own()
		return nil, err
	}
	return func() { g(); own() }, nil
}

func (l *Limiter) acquire(ctx context.Context, orgID uint32) (release func(), err error) {
	l.mu.Lock()
	o := l.orgs[orgID]
	if o == nil {
		o = &org{slots: make(chan struct{}, l.n)}
		l.orgs[orgID] = o
	}
	if o.refs >= l.n+maxQueued { // n running + maxQueued waiting: reject at once
		l.mu.Unlock()
		rejectedTotal.Inc()
		return nil, ErrBusy
	}
	o.refs++
	l.mu.Unlock()
	done := func() {
		l.mu.Lock()
		if o.refs--; o.refs == 0 {
			delete(l.orgs, orgID)
		}
		l.mu.Unlock()
	}

	t := time.NewTimer(l.wait)
	defer t.Stop()
	select {
	case o.slots <- struct{}{}:
		return func() { <-o.slots; done() }, nil
	case <-t.C:
		done()
		rejectedTotal.Inc()
		return nil, ErrBusy
	case <-ctx.Done():
		done()
		return nil, ctx.Err()
	}
}

// Runner is the semantic engine's Run (api.QueryRunner, mcpserver.QueryRunner).
type Runner interface {
	Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error)
}

type limitedRunner struct {
	Runner
	l *Limiter
}

// Run admits the query through the limiter.
func (r limitedRunner) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	release, err := r.l.Acquire(ctx, s.OrgID)
	if err != nil {
		return nil, err
	}
	defer release()
	return r.Runner.Run(ctx, s, q)
}

// Runner wraps r so its queries count against the limit (goal metrics run inside Run too).
func (l *Limiter) Runner(r Runner) Runner { return limitedRunner{r, l} }

// Org wraps a report of one org, fetch(ctx, orgID, site or sites, query), so every call counts against l. Wrap
// every analytics query an endpoint or tool runs: an unwrapped one bypasses the per-org and global caps.
func Org[S, Q, R any](l *Limiter, fetch func(context.Context, uint32, S, Q) (R, error)) func(context.Context, uint32, S, Q) (R, error) {
	return func(ctx context.Context, orgID uint32, s S, q Q) (R, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			var zero R
			return zero, err
		}
		defer release()
		return fetch(ctx, orgID, s, q)
	}
}

// Scope wraps a report run on a semantic.Scope, fetch(ctx, scope, query), like Org.
func Scope[Q, R any](l *Limiter, fetch func(context.Context, semantic.Scope, Q) (R, error)) func(context.Context, semantic.Scope, Q) (R, error) {
	return func(ctx context.Context, s semantic.Scope, q Q) (R, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			var zero R
			return zero, err
		}
		defer release()
		return fetch(ctx, s, q)
	}
}

// ScopeWith wraps a report run on a semantic.Scope with one more argument, fetch(ctx, scope, a, query), like Org
// (a funnel comparison's second query and a funnel batch run in the same slot).
func ScopeWith[A, Q, R any](l *Limiter, fetch func(context.Context, semantic.Scope, A, Q) (R, error)) func(context.Context, semantic.Scope, A, Q) (R, error) {
	return func(ctx context.Context, s semantic.Scope, a A, q Q) (R, error) {
		release, err := l.Acquire(ctx, s.OrgID)
		if err != nil {
			var zero R
			return zero, err
		}
		defer release()
		return fetch(ctx, s, a, q)
	}
}
