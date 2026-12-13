package iam

import (
	"context"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Shared counters for diagnostics (the collector's drop counts, collector/drops.go) in the Valkey that ShareLimits
// connected, so the api process can read what every collector replica counted. Same failure behaviour as the
// limits: errors back off and the caller keeps its own counts.

// SharedCounts reports whether Valkey is configured (ShareLimits ran).
func SharedCounts() bool { return sharedLimits.Load() != nil }

// AddSharedCounts adds n[field] to the fields of hash key and lets the hash expire ttl after the last write.
func AddSharedCounts(key string, n map[string]int64, ttl time.Duration) error {
	s := sharedLimits.Load()
	if s == nil || len(n) == 0 {
		return nil
	}
	return s.do(func(ctx context.Context) error {
		cmds := make(valkey.Commands, 0, len(n)+1)
		for f, v := range n {
			cmds = append(cmds, s.c.B().Hincrby().Key(key).Field(f).Increment(v).Build())
		}
		cmds = append(cmds, s.c.B().Pexpire().Key(key).Milliseconds(ttl.Milliseconds()).Build())
		for _, r := range s.c.DoMulti(ctx, cmds...) {
			if err := r.Error(); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReadSharedCounts returns the hashes of keys in order (empty for a missing key).
func ReadSharedCounts(keys []string) ([]map[string]int64, error) {
	s := sharedLimits.Load()
	out := make([]map[string]int64, len(keys))
	if s == nil || len(keys) == 0 {
		return out, nil
	}
	err := s.do(func(ctx context.Context) error {
		cmds := make(valkey.Commands, len(keys))
		for i, k := range keys {
			cmds[i] = s.c.B().Hgetall().Key(k).Build()
		}
		for i, r := range s.c.DoMulti(ctx, cmds...) {
			m, err := r.AsStrMap()
			if err != nil && !valkey.IsValkeyNil(err) {
				return err
			}
			out[i] = make(map[string]int64, len(m))
			for f, v := range m {
				out[i][f], _ = strconv.ParseInt(v, 10, 64)
			}
		}
		return nil
	})
	return out, err
}
