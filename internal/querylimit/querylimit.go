// Package querylimit caps the analytics queries one organization runs at once, so a single tenant (or one
// LLM-driven MCP client) cannot occupy ClickHouse for everyone. It wraps the semantic engine; REST and MCP map
// ErrBusy to 429 with Retry-After.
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

// ErrBusy means the organization already runs its maximum of queries and the wait for a slot timed out.
var ErrBusy = errors.New("too many concurrent queries for this organization; retry in a few seconds")

// RetryAfter is the Retry-After value (seconds) to send with ErrBusy.
const RetryAfter = "2"

var rejectedTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_query_rejected_total",
	Help: "Analytics queries rejected because their organization was at its concurrency limit.",
})

// Limiter admits at most n queries per org at a time; up to 2n more wait at most wait for a slot.
type Limiter struct {
	n    int
	wait time.Duration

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

// Acquire takes a slot of orgID, waiting at most the limiter's wait (or until ctx ends). Call release once done.
func (l *Limiter) Acquire(ctx context.Context, orgID uint32) (release func(), err error) {
	if l == nil {
		return func() {}, nil
	}
	l.mu.Lock()
	o := l.orgs[orgID]
	if o == nil {
		o = &org{slots: make(chan struct{}, l.n)}
		l.orgs[orgID] = o
	}
	if o.refs >= 3*l.n { // n running + 2n queued: reject at once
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

// Realtime wraps a realtime snapshot query (Engine.Realtime) so it counts against the limit.
func (l *Limiter) Realtime(fetch semantic.RealtimeFunc) semantic.RealtimeFunc {
	return func(ctx context.Context, orgID, siteID uint32, now time.Time) (*semantic.Realtime, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, now)
	}
}

// Transitions wraps a transitions query (Engine.Transitions) so it counts against the limit.
func (l *Limiter) Transitions(fetch semantic.TransitionsFunc) semantic.TransitionsFunc {
	return func(ctx context.Context, orgID, siteID uint32, q semantic.TransitionsQuery) (*semantic.Transitions, error) {
		release, err := l.Acquire(ctx, orgID)
		if err != nil {
			return nil, err
		}
		defer release()
		return fetch(ctx, orgID, siteID, q)
	}
}
