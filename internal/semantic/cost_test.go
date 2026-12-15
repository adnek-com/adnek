package semantic

import (
	"context"
	"errors"
	"testing"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// limitConn answers every query as ClickHouse does over max_bytes_to_read (code 307) and records the contexts.
type limitConn struct {
	driver.Conn
	ctxs []context.Context
}

var errTooManyBytes = &ch.Exception{Code: 307, Message: "Limit for (uncompressed) bytes to read exceeded"}

func (c *limitConn) Query(ctx context.Context, _ string, _ ...any) (driver.Rows, error) {
	c.ctxs = append(c.ctxs, ctx)
	return nil, errTooManyBytes
}

func (c *limitConn) QueryRow(ctx context.Context, _ string, _ ...any) driver.Row {
	c.ctxs = append(c.ctxs, ctx)
	return errRow{errTooManyBytes}
}

// TestQueryRowLimited: a QueryRow stopped at a WithQueryLimits bound reports ErrQueryLimit, as Query and Select do.
func TestQueryRowLimited(t *testing.T) {
	conn := costConn{Conn: &limitConn{}}
	ctx := WithQueryLimits(t.Context(), 1<<20, time.Second)
	var n uint64
	row := conn.QueryRow(ctx, "SELECT count() FROM events")
	if err := row.Scan(&n); !errors.Is(err, ErrQueryLimit) {
		t.Errorf("Scan: %v, want ErrQueryLimit", err)
	}
	if err := row.Err(); !errors.Is(err, ErrQueryLimit) {
		t.Errorf("Err: %v, want ErrQueryLimit", err)
	}
	if err := row.ScanStruct(&struct{}{}); !errors.Is(err, ErrQueryLimit) {
		t.Errorf("ScanStruct: %v, want ErrQueryLimit", err)
	}
}

// TestSharedVisitsCost: the shared-visits pre-scan of a row-filtered query runs with the caller's Cost and query limits.
func TestSharedVisitsCost(t *testing.T) {
	inner := &limitConn{}
	e := &Engine{conn: costConn{Conn: inner}, timeout: time.Minute}
	ctx, cost := WithCost(WithQueryLimits(t.Context(), 1<<20, time.Second))
	q := Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-31", rowFilter: &RowFilter{Dimension: "props.srv_customer", Value: "a"}}
	if _, err := e.sharedVisits(ctx, 1, q); !errors.Is(err, ErrQueryLimit) {
		t.Errorf("shared visits over the limit: %v, want ErrQueryLimit", err)
	}
	if len(inner.ctxs) != 1 || CostOf(inner.ctxs[0]) != cost {
		t.Errorf("the pre-scan ran without the caller's Cost (%d queries)", len(inner.ctxs))
	}
}
