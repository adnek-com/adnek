package semantic

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	ch "github.com/ClickHouse/clickhouse-go/v2"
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

// costConn is the engine's connection: queries run with a WithCost context report their progress to its Cost.
type costConn struct{ driver.Conn }

func metered(ctx context.Context) context.Context {
	c := CostOf(ctx)
	if c == nil {
		return ctx
	}
	return ch.Context(ctx, ch.WithProgress(func(p *ch.Progress) { c.Add(p.Rows, p.Bytes) })) // keeps ctx's settings
}

func (c costConn) Query(ctx context.Context, query string, args ...any) (driver.Rows, error) {
	return c.Conn.Query(metered(ctx), query, args...)
}

func (c costConn) QueryRow(ctx context.Context, query string, args ...any) driver.Row {
	return c.Conn.QueryRow(metered(ctx), query, args...)
}

func (c costConn) Select(ctx context.Context, dest any, query string, args ...any) error {
	return c.Conn.Select(metered(ctx), dest, query, args...)
}
