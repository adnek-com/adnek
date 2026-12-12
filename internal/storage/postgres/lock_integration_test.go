//go:build integration

package postgres

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Two processes migrating ClickHouse at once must run one after the other.
func TestWithAdvisoryLockSerialises(t *testing.T) {
	ctx, url, _ := setup(t)
	var inside, overlap atomic.Int32
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			err := WithAdvisoryLock(ctx, url, 42, func(context.Context) error {
				if inside.Add(1) > 1 {
					overlap.Add(1)
				}
				time.Sleep(200 * time.Millisecond)
				inside.Add(-1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if overlap.Load() != 0 {
		t.Fatalf("%d callers ran inside the lock at the same time", overlap.Load())
	}
}
