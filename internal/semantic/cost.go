package semantic

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Cost sums what the ClickHouse queries run with a context from WithCost read: rows and uncompressed bytes, as the
// server reports them in its progress packets (system.query_log's read_rows and read_bytes), and the data classes of
// the metrics and dimensions Engine.Run compiled (callers add the classes their other reads touch). Safe for
// concurrent use.
type Cost struct {
	rows, bytes atomic.Uint64
	mu          sync.Mutex
	classes     []string
}

// AddClasses records data classes read; a nil Cost records nothing.
func (c *Cost) AddClasses(classes ...string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cl := range classes {
		if cl != "" && !slices.Contains(c.classes, cl) {
			c.classes = append(c.classes, cl)
		}
	}
}

// Classes returns the data classes recorded, sorted; nil for a nil Cost.
func (c *Cost) Classes() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Sorted(slices.Values(c.classes))
}

// Add counts rows and bytes read.
func (c *Cost) Add(rows, bytes uint64) {
	c.rows.Add(rows)
	c.bytes.Add(bytes)
}

// Read returns the rows and bytes read so far; 0, 0 for a nil Cost.
func (c *Cost) Read() (rows, bytes uint64) {
	if c == nil {
		return 0, 0
	}
	return c.rows.Load(), c.bytes.Load()
}

type costKey struct{}

// WithCost returns ctx with a new Cost that every engine query run with it adds to.
func WithCost(ctx context.Context) (context.Context, *Cost) {
	c := &Cost{}
	return context.WithValue(ctx, costKey{}, c), c
}

// CostOf returns the Cost of ctx (WithCost), or nil.
func CostOf(ctx context.Context) *Cost {
	c, _ := ctx.Value(costKey{}).(*Cost)
	return c
}

// costConn is the engine's connection: queries run with a WithCost context report their progress to its Cost, and
// each carries the settings of its context (prepare: withSettings, WithQueryLimits, the tenant of the row policies).
type costConn struct {
	driver.Conn
	tenants  bool // send the tenant's custom settings (UseRowPolicies)
	required bool // refuse queries without a tenant (UseRowPolicies(true))
}

func (c costConn) Query(ctx context.Context, query string, args ...any) (driver.Rows, error) {
	ctx, err := c.prepare(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := c.Conn.Query(ctx, query, args...)
	if err != nil {
		return nil, limited(ctx, err)
	}
	return limitedRows{rows, ctx}, nil
}

func (c costConn) QueryRow(ctx context.Context, query string, args ...any) driver.Row {
	ctx, err := c.prepare(ctx)
	if err != nil {
		return errRow{err}
	}
	return limitedRow{c.Conn.QueryRow(ctx, query, args...), ctx}
}

func (c costConn) Select(ctx context.Context, dest any, query string, args ...any) error {
	ctx, err := c.prepare(ctx)
	if err != nil {
		return err
	}
	return limited(ctx, c.Conn.Select(ctx, dest, query, args...))
}

func (c costConn) Exec(ctx context.Context, query string, args ...any) error {
	ctx, err := c.prepare(ctx)
	if err != nil {
		return err
	}
	return c.Conn.Exec(ctx, query, args...)
}
