// Package safe keeps a panic in one unit of background work (an ingest batch, a job run) from killing the process:
// it becomes an error, handled like any other failure of that unit. HTTP handlers have their own recovery
// (httpserver.recoverPanics).
package safe

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// Call runs fn and returns its error, or a panic in fn as an error carrying the panic value and stack.
func Call(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v\n%s", v, debug.Stack())
		}
	}()
	return fn()
}

// Every runs fn after first, then every interval after the previous run ended, until ctx is done. A failing or
// panicking run is logged as "<name> failed" and retried at the next tick.
func Every(ctx context.Context, first, interval time.Duration, log *slog.Logger, name string, fn func(context.Context) error) {
	t := time.NewTimer(first)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := Call(func() error { return fn(ctx) }); err != nil && ctx.Err() == nil {
				log.Warn(name+" failed", "err", err)
			}
			t.Reset(interval)
		}
	}
}
