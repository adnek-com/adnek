package app

import (
	"log/slog"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/config"
)

// defaultSessionMaxBytes is the session store budget when no container memory limit is detected (256 MiB).
const defaultSessionMaxBytes = 256 << 20

// cgroupMemoryLimit returns the container memory limit in bytes from cgroup v2 or v1, or 0 when there is none
// ("max", v1's "unlimited" page-counter maximum, missing files or garbage). read is os.ReadFile outside tests.
func cgroupMemoryLimit(read func(string) ([]byte, error)) int64 {
	for _, p := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		b, err := read(p)
		if err != nil {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || n <= 0 || n >= 1<<60 { // v1 reports no limit as ~2^63
			continue
		}
		return n
	}
	return 0
}

// tuneMemory couples the Go runtime and the session store to the container memory limit: the soft limit is 90 % of
// it unless GOMEMLIMIT is set, and an unset (0) ADNEK_SESSION_MAX_BYTES becomes 25 % of it (256 MiB without a limit).
func tuneMemory(cfg *config.Config, log *slog.Logger, read func(string) ([]byte, error)) {
	limit := cgroupMemoryLimit(read)
	if limit > 0 && os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(limit / 10 * 9)
	}
	if cfg.SessionMaxBytes == 0 {
		cfg.SessionMaxBytes = defaultSessionMaxBytes
		if limit > 0 {
			cfg.SessionMaxBytes = int(limit / 4)
		}
	}
	goLimit := debug.SetMemoryLimit(-1) // reads the current value
	if goLimit == math.MaxInt64 {
		goLimit = 0 // none
	}
	log.Info("memory", "container_limit_bytes", limit, "go_memory_limit_bytes", goLimit,
		"session_max_bytes", cfg.SessionMaxBytes)
}
