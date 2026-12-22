package semantic

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// recordConn records every query of an engine (fakeConn keeps the last one only).
type recordConn struct {
	*fakeConn
	sqls []string
	args [][]any
}

func (r *recordConn) Query(ctx context.Context, sql string, args ...any) (driver.Rows, error) {
	r.sqls, r.args = append(r.sqls, sql), append(r.args, args)
	r.rows.i = 0
	return r.fakeConn.Query(ctx, sql, args...)
}

// TestScopeRowFilterCompare: an embed scope's row filter is in both queries of a comparison (the period and the
// comparison window), also with a time series, and on visit-level trusted dimensions.
func TestScopeRowFilterCompare(t *testing.T) {
	for _, dim := range []string{"props.srv_customer_id", "visit_props.srv_customer_id"} {
		conn := &recordConn{fakeConn: &fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[uint64]()}}, data: [][]any{{uint64(1)}}}}}
		e := NewEngine(conn, DefaultCatalog(), time.Second)
		s := Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &RowFilter{Dimension: dim, Value: "c-42"}}
		q := Query{SiteIDs: []uint32{1}, From: "2026-01-08", To: "2026-01-14", CompareFrom: "2026-01-01", CompareTo: "2026-01-07",
			Metrics: []string{"visits"}, Filters: []Filter{{Dimension: dim, Op: "neq", Values: []string{"c-7"}}}}
		if _, err := e.Run(context.Background(), s, q); err != nil {
			t.Fatalf("%s: %v", dim, err)
		}
		if len(conn.sqls) != 4 {
			t.Fatalf("%s: %d queries, want the shared visits and the query, of the period and of its comparison", dim, len(conn.sqls))
		}
		for i, sql := range conn.sqls {
			named := strings.Contains(sql, "srv_customer_id") || slices.Contains(conn.args[i], any("srv_customer_id"))
			if !named || !slices.Contains(conn.args[i], any("c-42")) {
				t.Errorf("%s: query %d without the row filter: %s %v", dim, i, sql, conn.args[i])
			}
		}
	}
}

// TestScopeRowFilterHistory: new vs returning and the visit number count a visitor's earlier visits of every subject, so
// a row-filtered scope refuses them, as dimension and as filter; without a row filter they work.
func TestScopeRowFilterHistory(t *testing.T) {
	conn := &recordConn{fakeConn: &fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[uint64]()}}, data: [][]any{{uint64(1)}}}}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	embed := Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &RowFilter{Dimension: "props.srv_customer_id", Value: "c-42"}}
	for _, id := range []string{"visitor_type", "visit_number"} {
		for name, q := range map[string]Query{
			"dimension": {SiteIDs: []uint32{1}, From: "2026-01-08", To: "2026-01-14", Metrics: []string{"visits"}, Dimensions: []string{id}},
			"filter": {SiteIDs: []uint32{1}, From: "2026-01-08", To: "2026-01-14", Metrics: []string{"visits"},
				Filters: []Filter{{Dimension: id, Op: "eq", Values: []string{"1"}}}},
		} {
			if _, err := e.Run(t.Context(), embed, q); !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), "row filter") {
				t.Errorf("%s as %s under a row filter: %v", id, name, err)
			}
			// The fake connection answers one column, so only the refusal matters here.
			if _, err := e.Run(t.Context(), Scope{OrgID: 1, SiteIDs: []uint32{1}}, q); err != nil && strings.Contains(err.Error(), "row filter") {
				t.Errorf("%s as %s without a row filter: %v", id, name, err)
			}
		}
	}
}

// TestSharedVisitsActiveLookback: active-user metrics read 29 days before the period, so the shared visits a
// row-filtered scope leaves out are looked up from there too.
func TestSharedVisitsActiveLookback(t *testing.T) {
	conn := &recordConn{fakeConn: &fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[uint64]()}}, data: [][]any{{uint64(1)}}}}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &RowFilter{Dimension: "props.srv_customer_id", Value: "c-42"}}
	q := Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-31", Timezone: "UTC", Metrics: []string{"mau"}}
	_, _ = e.Run(context.Background(), s, q)
	if len(conn.args) == 0 || !strings.Contains(conn.sqls[0], "HAVING countIf") {
		t.Fatalf("no shared-visits query: %v", conn.sqls)
	}
	want := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC) // 29 days before March 1 and a day of margin
	if lo, ok := conn.args[0][2].(time.Time); !ok || lo.After(want) {
		t.Errorf("shared visits from %v, want at or before %v", conn.args[0][2], want)
	}
}
