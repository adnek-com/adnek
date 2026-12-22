package clickhouse

import (
	"testing"
	"time"
)

// TestRecordingWhere: the destructive recording queries accept only expiry, a whole site and some of its visits; an
// unset org or site or an empty visit list is refused instead of selecting everything.
func TestRecordingWhere(t *testing.T) {
	before := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		org, site uint32
		ids       []uint64
		before    time.Time
		ok        bool
	}{
		"expiry":           {before: before, ok: true},
		"site":             {org: 1, site: 2, ok: true},
		"visits":           {org: 1, site: 2, ids: []uint64{3}, ok: true},
		"everything":       {},
		"org without site": {org: 1},
		"visits, no org":   {site: 2, ids: []uint64{3}, before: before},
		"empty visits":     {org: 1, site: 2, ids: []uint64{}},
	} {
		where, _, err := recordingWhere(c.org, c.site, c.ids, c.before)
		if (err == nil) != c.ok || (c.ok && where == "") {
			t.Errorf("%s: where %q, err %v, want ok %v", name, where, err, c.ok)
		}
	}
}
