package semantic

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

// TestExceptionFilters compiles report filters into conditions on exception rows: event- and visit-level columns
// directly, a per-visit aggregate through the visits of the scope; dimensions without a value on an exception fail.
func TestExceptionFilters(t *testing.T) {
	c := DefaultCatalog()
	conds, args, err := c.exceptionFilters([]Filter{
		{Dimension: "country", Op: "eq", Values: []string{"DE"}},
		{Dimension: "page", Op: "starts_with", Values: []string{"/shop"}},
		{Dimension: "exit_page", Op: "eq", Values: []string{"/bye"}},
	}, "SCOPE", []any{"scope"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"country = ?", "startsWith(path, ?)",
		"session_id IN (SELECT session_id FROM events WHERE SCOPE GROUP BY session_id HAVING argMaxIf(path, ts, type = 'pageview') = ?)"}
	if !slices.Equal(conds, want) || !reflect.DeepEqual(args, []any{"DE", "/shop", "scope", "/bye"}) {
		t.Errorf("conds = %q, args = %v", conds, args)
	}
	for _, f := range []Filter{
		{Dimension: "visit_number", Op: "eq", Values: []string{"1"}},
		{Dimension: "product_sku", Op: "eq", Values: []string{"x"}},
		{Dimension: "nope", Op: "eq", Values: []string{"x"}},
	} {
		if _, _, err := c.exceptionFilters([]Filter{f}, "SCOPE", nil); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", f.Dimension, err)
		}
	}
	if _, _, err := c.exceptionFilters(make([]Filter, maxFilters+1), "SCOPE", nil); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("too many filters: err = %v", err)
	}
}

// TestErrorGroupsFilterChecks rejects visitor-level filters without visits:read and invalid filters before any query.
func TestErrorGroupsFilterChecks(t *testing.T) {
	e := NewEngine(nil, DefaultCatalog(), time.Second)
	now := time.Now()
	q := ErrorGroupQuery{From: now.AddDate(0, 0, -1), To: now, Filters: []Filter{{Dimension: "user_id", Op: "eq", Values: []string{"u"}}}}
	if _, err := e.ErrorGroups(t.Context(), 1, 1, q); !errors.Is(err, ErrVisitorLevel) {
		t.Errorf("visitor-level filter without visits:read: err = %v", err)
	}
	q.VisitorLevel, q.Filters = true, []Filter{{Dimension: "visit_number", Op: "eq", Values: []string{"1"}}}
	if _, err := e.ErrorGroups(t.Context(), 1, 1, q); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("visit dimension filter: err = %v", err)
	}
}
