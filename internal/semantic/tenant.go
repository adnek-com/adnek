package semantic

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Row policies (docs/configuration.md "Row policies", deploy/compose/clickhouse-reader.xml): adnek's read user sees
// only the rows of the organization, sites and embed subject a query names in the custom settings SQL_adnek_*, a
// second line of defense behind the filters compile writes into the SQL. Every exported analysis names its tenant
// (scoped) from the same arguments it compiles with; costConn sends it with each query (the names and formats are
// storage/clickhouse.tenantSettings').

// ErrNoTenant is returned for a query of an engine with active row policies (UseRowPolicies) whose context names no
// tenant: under the policies it would read nothing, which must not pass for "no data".
var ErrNoTenant = errors.New("semantic: query without a tenant under the read user's row policies")

type tenant struct {
	org   uint32
	sites []uint32   // nil: every site of org
	rf    *RowFilter // nil: none
}

type tenantKey struct{}

// scoped returns ctx whose engine queries read as org orgID's: only sites (nil: all) and rf's subject (nil: none). A
// tenant of the same org already on ctx (the analysis that runs this one) keeps its sites and subject where it has any.
func scoped(ctx context.Context, orgID uint32, sites []uint32, rf *RowFilter) context.Context {
	t := tenant{orgID, sites, rf}
	if outer, ok := ctx.Value(tenantKey{}).(tenant); ok && outer.org == orgID {
		if outer.sites != nil {
			t.sites = outer.sites
		}
		if outer.rf != nil {
			t.rf = outer.rf
		}
	}
	return context.WithValue(ctx, tenantKey{}, t)
}

// settings are the custom settings the row policies read.
func (t tenant) settings(s ch.Settings) {
	ids := make([]string, len(t.sites))
	for i, id := range t.sites {
		ids[i] = strconv.FormatUint(uint64(id), 10)
	}
	var key, value string // the subject: a custom property (embed tokens filter on props.srv_* or visit_props.srv_*)
	if f := t.rf; f != nil {
		// No custom property (compile refuses such a filter): still a subject, so the policies show no subject-less table.
		key, value = f.Dimension, f.Value
		if k, err := rowFilterKey(f); err == nil {
			key = k
		}
	}
	for k, v := range map[string]string{"org": strconv.FormatUint(uint64(t.org), 10), "sites": strings.Join(ids, ","),
		"subject_key": key, "subject": value} {
		s["SQL_adnek_"+k] = ch.CustomSetting{Value: v}
	}
}

// UseRowPolicies makes every query send its tenant as the custom settings of the read user's row policies; active (the
// policies are in place, storage/clickhouse.DB.RowPolicies) also refuses queries without one (ErrNoTenant).
func (e *Engine) UseRowPolicies(active bool) {
	if c, ok := e.conn.(costConn); ok {
		c.tenants, c.required = true, active
		e.conn = c
	}
}

type settingsKey struct{}

// withSettings returns ctx with s added to the ClickHouse settings of the engine's queries (costConn sends them
// together with the tenant's).
func withSettings(ctx context.Context, s ch.Settings) context.Context {
	if prev, ok := ctx.Value(settingsKey{}).(ch.Settings); ok {
		merged := maps.Clone(prev)
		maps.Copy(merged, s)
		s = merged
	}
	return context.WithValue(ctx, settingsKey{}, s)
}

// ErrQueryLimit wraps the errors of queries over a WithQueryLimits bound. It wraps ErrInvalidQuery, so callers show its
// message: what to narrow.
var ErrQueryLimit = fmt.Errorf("%w: query over this connection's limit", ErrInvalidQuery)

type limitsKey struct{}

type queryLimits struct {
	maxBytes int64
	timeout  time.Duration
}

// WithQueryLimits bounds every engine query run with ctx: at most maxBytes uncompressed bytes read (ClickHouse
// max_bytes_to_read; 0 = no bound) and at most timeout (max_execution_time, never above the engine's; 0 = the
// engine's). MCP sets them per tool call (ADNEK_MCP_MAX_BYTES_PER_QUERY, ADNEK_MCP_QUERY_TIMEOUT).
func WithQueryLimits(ctx context.Context, maxBytes int64, timeout time.Duration) context.Context {
	return context.WithValue(ctx, limitsKey{}, queryLimits{maxBytes, timeout})
}

// limited wraps err in ErrQueryLimit when ClickHouse stopped the query at a WithQueryLimits bound of ctx.
func limited(ctx context.Context, err error) error {
	l, ok := ctx.Value(limitsKey{}).(queryLimits)
	var ex *ch.Exception
	if !ok || !errors.As(err, &ex) {
		return err
	}
	switch ex.Code {
	case 307: // TOO_MANY_BYTES
		return fmt.Errorf("%w: it would read more than %s; narrow the period, the sites or the filters", ErrQueryLimit, Bytes(l.maxBytes))
	case 159: // TIMEOUT_EXCEEDED
		return fmt.Errorf("%w: it ran longer than %s; narrow the period, the sites or the filters", ErrQueryLimit, l.timeout)
	}
	return err
}

// prepare returns ctx with the ClickHouse options of one engine query: the settings of withSettings and
// WithQueryLimits, the tenant's (UseRowPolicies) and the progress callback of ctx's Cost.
func (c costConn) prepare(ctx context.Context) (context.Context, error) {
	var opts []ch.QueryOption
	if cost := CostOf(ctx); cost != nil {
		opts = append(opts, ch.WithProgress(func(p *ch.Progress) { cost.Add(p.Rows, p.Bytes) }))
	}
	s, _ := ctx.Value(settingsKey{}).(ch.Settings)
	s = maps.Clone(s)
	if s == nil {
		s = ch.Settings{}
	}
	if l, ok := ctx.Value(limitsKey{}).(queryLimits); ok {
		if l.maxBytes > 0 {
			s["max_bytes_to_read"] = l.maxBytes
		}
		if secs := int(math.Ceil(l.timeout.Seconds())); secs > 0 {
			if cur, ok := s["max_execution_time"].(int); !ok || secs < cur {
				s["max_execution_time"] = secs
			}
		}
	}
	if t, ok := ctx.Value(tenantKey{}).(tenant); ok && c.tenants {
		t.settings(s)
	} else if c.required {
		return ctx, ErrNoTenant
	}
	if len(s) > 0 {
		opts = append(opts, ch.WithSettings(s))
	}
	if len(opts) == 0 {
		return ctx, nil
	}
	return ch.Context(ctx, opts...), nil // keeps ctx's other ClickHouse options
}

// limitedRows reports a WithQueryLimits bound hit while reading as ErrQueryLimit.
type limitedRows struct {
	driver.Rows
	ctx context.Context
}

func (r limitedRows) Err() error { return limited(r.ctx, r.Rows.Err()) }

// limitedRow is limitedRows for QueryRow.
type limitedRow struct {
	row driver.Row
	ctx context.Context
}

func (r limitedRow) Err() error             { return limited(r.ctx, r.row.Err()) }
func (r limitedRow) Scan(dest ...any) error { return limited(r.ctx, r.row.Scan(dest...)) }
func (r limitedRow) ScanStruct(dest any) error {
	return limited(r.ctx, r.row.ScanStruct(dest))
}

// errRow is the row of a query refused before it ran.
type errRow struct{ err error }

func (r errRow) Err() error           { return r.err }
func (r errRow) Scan(...any) error    { return r.err }
func (r errRow) ScanStruct(any) error { return r.err }

// Bytes formats n for messages: MiB from 1 MiB on, else bytes.
func Bytes(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d MiB", n>>20)
}
