//go:build integration

package iam

import (
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Counts added by two replicas sum up in one hash; a missing key reads as empty.
func TestSharedCounts(t *testing.T) {
	ctx := t.Context()
	ctr, err := testcontainers.Run(ctx, "valkey/valkey:8-alpine",
		testcontainers.WithExposedPorts("6379/tcp"), testcontainers.WithWaitStrategy(wait.ForListeningPort("6379/tcp")))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	addr, err := ctr.PortEndpoint(ctx, "6379/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	stop, err := ShareLimits("redis://"+addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if !SharedCounts() {
		t.Fatal("SharedCounts = false with Valkey")
	}
	for _, n := range []map[string]int64{{"dnt": 2}, {"dnt": 1, "host": 4}} {
		if err := AddSharedCounts("adnek:test:1", n, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ReadSharedCounts([]string{"adnek:test:1", "adnek:test:none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["dnt"] != 3 || got[0]["host"] != 4 || len(got[1]) != 0 {
		t.Errorf("ReadSharedCounts = %v", got)
	}
}
