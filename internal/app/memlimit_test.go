package app

import (
	"io"
	"io/fs"
	"log/slog"
	"testing"

	"github.com/adnek-com/adnek/internal/config"
)

const (
	cgroupV2 = "/sys/fs/cgroup/memory.max"
	cgroupV1 = "/sys/fs/cgroup/memory/memory.limit_in_bytes"
)

func fakeCgroup(files map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, fs.ErrNotExist
	}
}

func TestCgroupMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  int64
	}{
		{"v2 limit", map[string]string{cgroupV2: "536870912\n"}, 512 << 20},
		{"v2 max", map[string]string{cgroupV2: "max\n"}, 0},
		{"v1 limit", map[string]string{cgroupV1: "1073741824\n"}, 1 << 30},
		{"v1 unlimited", map[string]string{cgroupV1: "9223372036854771712\n"}, 0},
		{"v2 max, v1 limit", map[string]string{cgroupV2: "max", cgroupV1: "268435456"}, 256 << 20},
		{"garbage", map[string]string{cgroupV2: "lots", cgroupV1: "-1"}, 0},
		{"empty", map[string]string{cgroupV2: ""}, 0},
		{"no cgroup", nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cgroupMemoryLimit(fakeCgroup(tc.files)); got != tc.want {
				t.Errorf("limit = %d, want %d", got, tc.want)
			}
		})
	}
}

// An unset session budget follows the container limit; an explicit one is kept. GOMEMLIMIT is set so the test
// does not change the runtime's soft limit.
func TestTuneMemorySessionBudget(t *testing.T) {
	t.Setenv("GOMEMLIMIT", "off")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct {
		name       string
		files      map[string]string
		configured int
		want       int
	}{
		{"quarter of the limit", map[string]string{cgroupV2: "1073741824"}, 0, 256 << 20},
		{"small pod", map[string]string{cgroupV2: "402653184"}, 0, 96 << 20},
		{"no limit", nil, 0, defaultSessionMaxBytes},
		{"explicit value wins", map[string]string{cgroupV2: "402653184"}, 123, 123},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Config{SessionMaxBytes: tc.configured}
			tuneMemory(&cfg, log, fakeCgroup(tc.files))
			if cfg.SessionMaxBytes != tc.want {
				t.Errorf("session max bytes = %d, want %d", cfg.SessionMaxBytes, tc.want)
			}
		})
	}
}
