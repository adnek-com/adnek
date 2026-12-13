package semantic

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestCheckGroupFunnel(t *testing.T) {
	members := []uint32{1, 2}
	goals := []sites.Goal{{ID: 7, SiteID: 2}, {ID: 8, SiteID: 3}}
	two := func(b sites.GroupFunnelStep) []GroupFunnelStep { return []GroupFunnelStep{{SiteID: 1}, b} }
	for _, c := range []struct {
		name   string
		steps  []GroupFunnelStep
		window int
		want   string // "" = valid
	}{
		{"any page, path and goal", []GroupFunnelStep{{SiteID: 1}, {SiteID: 1, Path: "/blog/"}, {SiteID: 2, GoalID: 7, Label: "Bought"}}, 7, ""},
		{"default window", two(sites.GroupFunnelStep{SiteID: 2}), 0, ""},
		{"one step", []GroupFunnelStep{{SiteID: 1}}, 7, "2-10 steps"},
		{"eleven steps", make([]GroupFunnelStep, 11), 7, "2-10 steps"},
		{"window too long", two(sites.GroupFunnelStep{SiteID: 2}), 31, "window_days"},
		{"negative window", two(sites.GroupFunnelStep{SiteID: 2}), -1, "window_days"},
		{"site outside the group", two(sites.GroupFunnelStep{SiteID: 3}), 7, "step 2: site 3 is not in the group"},
		{"goal of another site", two(sites.GroupFunnelStep{SiteID: 1, GoalID: 7}), 7, "step 2: unknown goal 7"},
		{"unknown goal", two(sites.GroupFunnelStep{SiteID: 2, GoalID: 9}), 7, "unknown goal 9"},
		{"path at the limit", two(sites.GroupFunnelStep{SiteID: 2, Path: "/" + strings.Repeat("a", 1023)}), 7, ""},
		{"path too long", two(sites.GroupFunnelStep{SiteID: 2, Path: "/" + strings.Repeat("a", 1024)}), 7, "path too long"},
		{"label too long", two(sites.GroupFunnelStep{SiteID: 2, Label: strings.Repeat("ä", 101)}), 7, "label too long"},
	} {
		err := CheckGroupFunnel(c.steps, c.window, members, goals)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

// levelConn answers every funnel query with the same windowFunnel levels and counts the queries.
type levelConn struct {
	driver.Conn
	queries int
	levels  [][2]uint64 // (level, people with exactly that level)
}

func (c *levelConn) Query(context.Context, string, ...any) (driver.Rows, error) {
	c.queries++
	return &levelRows{rows: c.levels, i: -1}, nil
}

type levelRows struct {
	driver.Rows
	rows [][2]uint64
	i    int
}

func (r *levelRows) Next() bool { r.i++; return r.i < len(r.rows) }
func (r *levelRows) Scan(dest ...any) error {
	*dest[0].(*uint8), *dest[1].(*uint64) = uint8(r.rows[r.i][0]), r.rows[r.i][1]
	return nil
}
func (r *levelRows) Close() error { return nil }
func (r *levelRows) Err() error   { return nil }

// The batch runs every valid funnel on its own, in order; a funnel the group cannot answer gets its error and
// costs no query; the period is checked once for the whole batch.
func TestGroupFunnelBatch(t *testing.T) {
	conn := &levelConn{levels: [][2]uint64{{1, 10}, {2, 3}, {3, 1}}} // 14 entered, 4 reached step 2, 1 step 3
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	members := []uint32{1, 2}
	q := func(steps ...GroupFunnelStep) GroupFunnelQuery {
		return GroupFunnelQuery{From: "2026-03-01", To: "2026-03-31", Steps: steps}
	}
	heads, err := e.GroupFunnelBatch(t.Context(), 1, members, []GroupFunnelQuery{
		q(GroupFunnelStep{SiteID: 1}, GroupFunnelStep{SiteID: 2}),
		q(GroupFunnelStep{SiteID: 1}, GroupFunnelStep{SiteID: 5}),
		q(GroupFunnelStep{SiteID: 1}, GroupFunnelStep{SiteID: 2, Path: "/a"}, GroupFunnelStep{SiteID: 2, Path: "/b"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if conn.queries != 2 {
		t.Errorf("queries = %d, want 2 (the invalid funnel runs none)", conn.queries)
	}
	if h := heads[0]; h.Entered != 14 || h.Completed != 4 || h.Conversion != 0.2857 || h.Error != "" {
		t.Errorf("two steps = %+v", h)
	}
	if h := heads[1]; h.Error != "step 2: site 5 is not in the group" || h.Entered != 0 {
		t.Errorf("invalid funnel = %+v", h)
	}
	if h := heads[2]; h.Entered != 14 || h.Completed != 1 || h.Conversion != 0.0714 {
		t.Errorf("three steps = %+v", h)
	}
	if _, err := e.GroupFunnelBatch(t.Context(), 1, members, []GroupFunnelQuery{{From: "2026-01-01", To: "2026-12-31",
		Steps: []GroupFunnelStep{{SiteID: 1}, {SiteID: 2}}}}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("a period over 92 days = %v, want the batch to fail", err)
	}
	if _, err := e.GroupFunnelBatch(t.Context(), 1, members, make([]GroupFunnelQuery, FunnelBatchMax+1)); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("51 funnels = %v, want ErrInvalidQuery", err)
	}

	// A run with a comparison period is two queries in the same call (one query-limit slot).
	conn.queries = 0
	r, err := e.GroupFunnel(t.Context(), 1, members, GroupFunnelQuery{From: "2026-03-01", To: "2026-03-31",
		Steps: []GroupFunnelStep{{SiteID: 1}, {SiteID: 2}}, Compare: &FunnelPeriod{From: "2026-02-01", To: "2026-02-28"}})
	if err != nil || conn.queries != 2 || r.Previous == nil || r.Previous.Steps[1].People != 4 || r.Steps[0].People != 14 {
		t.Errorf("compare = %+v, %v (queries %d)", r, err, conn.queries)
	}
}
