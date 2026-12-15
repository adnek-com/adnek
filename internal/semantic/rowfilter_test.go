package semantic

import (
	"context"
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
