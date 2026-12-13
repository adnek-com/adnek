package semantic

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPathsValidation(t *testing.T) {
	e := NewEngine(nil, DefaultCatalog(), 0)
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}}
	for name, q := range map[string]PathsQuery{
		"start and end": {StartPage: "/a", EndPage: "/b"},
		"steps low":     {Steps: 1},
		"steps high":    {Steps: 11},
		"nodes":         {Nodes: 21},
		"range":         {To: "2026-08-01"},
		"long page":     {StartPage: "/" + strings.Repeat("x", maxValueLen)},
		"filter":        {Filters: []Filter{{Dimension: "nope", Op: "eq", Values: []string{"x"}}}},
	} {
		q.From = "2026-03-01"
		if q.To == "" {
			q.To = "2026-03-31"
		}
		if _, err := e.Paths(context.Background(), s, q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", name, err)
		}
	}
	q := PathsQuery{From: "2026-03-01", To: "2026-03-31", Filters: []Filter{{Dimension: "user_id", Op: "eq", Values: []string{"u"}}}}
	if _, err := e.Paths(context.Background(), s, q); !errors.Is(err, ErrVisitorLevel) {
		t.Errorf("visitor-level filter without visits:read: err = %v", err)
	}
}

func TestPathsSQL(t *testing.T) {
	for _, c := range []struct {
		q    PathsQuery
		mode string
		want []string
	}{
		{PathsQuery{}, PathsEntry, []string{"arraySlice(d, 1, 6) AS p", "LIMIT 5 BY step", "step <= 5"}},
		{PathsQuery{StartPage: "/pricing", Steps: 3, Nodes: 8}, PathsStart, []string{"arraySlice(d, indexOf(d, ?), 4) AS p", "WHERE has(d, ?)", "LIMIT 8 BY step", "path = ?"}},
		{PathsQuery{EndPage: "/checkout", Steps: 10}, PathsEnd, []string{"arraySlice(arrayReverse(arraySlice(d, 1, indexOf(d, ?))), 1, 11) AS p"}},
	} {
		c.q.From, c.q.To = "2026-03-01", "2026-03-31"
		c.q.Filters = []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}, {Dimension: "page", Op: "neq", Values: []string{"/x"}}}
		sql, args, out, err := DefaultCatalog().compilePaths(1, []uint32{1}, c.q)
		if err != nil {
			t.Fatal(err)
		}
		if out.Mode != c.mode {
			t.Errorf("mode = %s, want %s", out.Mode, c.mode)
		}
		for _, w := range append(c.want, "x != raw[i - 1]", "HAVING min(ts) >= ? AND min(ts) < ?", "session_id NOT IN") {
			if !strings.Contains(sql, w) {
				t.Errorf("%s: SQL lacks %q:\n%s", c.mode, w, sql)
			}
		}
		if n := strings.Count(sql, "?"); n != len(args) {
			t.Errorf("%s: %d placeholders, %d args", c.mode, n, len(args))
		}
		if strings.Contains(sql, "/pricing") || strings.Contains(sql, "'DE'") {
			t.Errorf("user values inlined:\n%s", sql)
		}
	}
}

func TestAssemblePaths(t *testing.T) {
	// 10 paths: / → /a (4: 1 leaves, 3 go on to /b), / → other (2), / leaves (1), /x (other) → /a (3, all leave).
	rows := []pathRow{
		{step: 1, node: "/", more: true, next: "/a", n: 4},
		{step: 1, node: "/", more: true, next: "", n: 2},
		{step: 1, node: "/", n: 1},
		{step: 1, node: "", more: true, next: "/a", n: 3},
		{step: 2, node: "/a", n: 4},
		{step: 2, node: "/a", more: true, next: "/b", n: 3},
		{step: 2, node: "", n: 2},
		{step: 3, node: "/b", n: 3},
	}
	got := assemblePaths(&Paths{Mode: PathsEntry, Steps: []PathStep{}}, rows, 5)
	want := &Paths{Mode: PathsEntry, Visits: 10, Steps: []PathStep{
		{Step: 1, Visits: 10, DropOff: 1,
			Nodes: []PathNode{{Page: "/", Visits: 7, DropOff: 1}, {Other: true, Visits: 3}},
			Links: []PathLink{{From: "/", To: "/a", Visits: 4}, {From: "", To: "/a", Visits: 3}, {From: "/", To: "", Visits: 2}}},
		{Step: 2, Visits: 9, DropOff: 6,
			Nodes: []PathNode{{Page: "/a", Visits: 7, DropOff: 4}, {Other: true, Visits: 2, DropOff: 2}},
			Links: []PathLink{{From: "/a", To: "/b", Visits: 3}}},
		{Step: 3, Visits: 3, DropOff: 3, Nodes: []PathNode{{Page: "/b", Visits: 3, DropOff: 3}}, Links: []PathLink{}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("assemblePaths =\n%+v\nwant\n%+v", got, want)
	}
	if empty := assemblePaths(&Paths{Mode: PathsEntry, Steps: []PathStep{}}, nil, 5); empty.Visits != 0 || len(empty.Steps) != 0 {
		t.Errorf("no rows = %+v", empty)
	}
}

// A path that goes on after the last shown step is no drop-off there and links nowhere.
func TestAssemblePathsLastStep(t *testing.T) {
	rows := []pathRow{
		{step: 1, node: "/", more: true, next: "/a", n: 5},
		{step: 2, node: "/a", more: true, n: 3}, // goes on to step 3, not shown
		{step: 2, node: "/a", n: 2},
	}
	got := assemblePaths(&Paths{Mode: PathsEntry, Steps: []PathStep{}}, rows, 2)
	if st := got.Steps[1]; st.Visits != 5 || st.DropOff != 2 || st.Nodes[0].DropOff != 2 || len(st.Links) != 0 {
		t.Errorf("last step = %+v", st)
	}
}
