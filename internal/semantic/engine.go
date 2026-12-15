package semantic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/adnek-com/adnek/internal/sites"
)

// Engine runs semantic queries against ClickHouse.
type Engine struct {
	conn         driver.Conn
	cat          *Catalog
	timeout      time.Duration
	goals        *orgCache[sites.Goal]             // nil until UseGoals
	calcs        *orgCache[sites.CalculatedMetric] // nil until UseCalculatedMetrics (calcmetrics.go)
	sites        SiteSource                        // nil until UseSites (currency check, ecommerce.go)
	network      OrgSiteSource                     // nil until UseNetwork (own_websites channel, own-website traffic: network.go)
	zones        SiteLister                        // nil until UseSiteZones (local-day rollups of sites outside UTC: rollup.go)
	channelRules *orgCache[sites.ChannelRule]      // nil until UseChannelRules (custom_channel: channels.go)
	errorStates  ErrorStateSource                  // nil until UseErrorStates (error group states: errorgroups.go)
}

// NewEngine returns an engine; timeout bounds every query (client context and ClickHouse max_execution_time).
func NewEngine(conn driver.Conn, cat *Catalog, timeout time.Duration) *Engine {
	return &Engine{conn: costConn{Conn: conn}, cat: cat, timeout: timeout} // cost.go: rows and bytes read per WithCost context
}

// Run validates, compiles and executes q within the authorized scope s (scope.go): sites outside s and
// visitor-level fields without s.VisitorLevel are rejected before anything is compiled.
func (e *Engine) Run(ctx context.Context, s Scope, q Query) (*Result, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)

	if q.CompareFrom != "" || q.CompareTo != "" { // the query twice, second result as Comparison (compare.go)
		return e.runCompared(ctx, s, q)
	}
	q = s.withoutSubscriptions(s.withRowFilter(q))                        // before the checks: a scope's row filter is part of every query it runs
	cat, err := e.rulesCatalog(ctx, s.OrgID, e.catalogFor(s.OrgID, q), q) // network.go, channels.go
	if err != nil {
		return nil, err
	}
	if err := cat.check(s, q); err != nil {
		return nil, err
	}
	orgID := s.OrgID
	calcs, err := e.calcsFor(ctx, orgID, q) // calcmetrics.go
	if err != nil {
		return nil, fmt.Errorf("load calculated metrics: %w", err)
	}
	qx := q // the metric ids with the operands of calculated metrics, for the checks below
	qx.Metrics = withOperands(q.Metrics, calcs)
	if err := cat.checkClasses(s, qx); err != nil { // the operands of calculated metrics
		return nil, err
	}
	CostOf(ctx).AddClasses(cat.classes(qx)...) // the mcp.tool_called entry's classes
	if err := e.checkCurrency(ctx, qx); err != nil {
		return nil, err
	}
	goals, err := e.goalsFor(ctx, orgID, qx)
	if err != nil {
		return nil, fmt.Errorf("load goals: %w", err)
	}
	if q.shared, err = e.sharedVisits(ctx, orgID, q); err != nil { // scope.go
		return nil, err
	}
	cq, err := cat.compile(orgID, q, goals, calcs)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	if rq := e.rollup(ctx, cat, orgID, q, cq); rq != nil { // closed days pre-aggregated, same results (rollup.go)
		cq = rq
	}

	rows, err := e.conn.Query(ctx, cq.sql, cq.args...)
	if err != nil {
		return nil, fmt.Errorf("run query: %w", err)
	}
	defer rows.Close()

	types := rows.ColumnTypes()
	if len(types) != len(cq.columns) {
		return nil, fmt.Errorf("run query: got %d columns, want %d", len(types), len(cq.columns))
	}
	res := &Result{Columns: cq.columns, Rows: [][]any{}}
	for rows.Next() {
		row, err := scanRow(rows.Scan, types, cq)
		if err != nil {
			return nil, fmt.Errorf("scan row: %w", err)
		}
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	cat.fillBuckets(res, q) // compare.go
	if !cq.totals {
		return res, nil
	}
	var total []any
	switch {
	case cq.grouped:
		// The WITH TOTALS block arrives after the last data block, i.e. once Next returned false.
		total, err = scanRow(rows.Totals, types, cq)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("scan totals: %w", err)
		}
	case len(res.Rows) == 1: // without GROUP BY the single aggregate row is the total
		total = res.Rows[0]
	}
	if total != nil {
		res.Totals = map[string]any{}
		for i, c := range cq.columns {
			if c.Kind == "metric" {
				res.Totals[c.ID] = total[i]
			}
		}
	}
	return res, nil
}

// queryContext bounds a report query: the engine timeout (client side and ClickHouse max_execution_time) and the
// per-query memory settings.
func (e *Engine) queryContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	return withSettings(ctx, ch.Settings{
		"max_execution_time": max(1, int(math.Ceil(e.timeout.Seconds()))),
		// Session mode groups by session_id over the whole range: spill large GROUP BYs to disk and fail a
		// single oversized query alone instead of pushing the server into its global memory limit.
		// ponytail: fixed per-query limits; make them configurable next to the timeout if a deployment needs it.
		"max_bytes_before_external_group_by": 1 << 30,
		"max_memory_usage":                   4 << 30,
		// Session mode over the visits table reads with FINAL: its key includes the visit day, so a key never
		// spans two (monthly) partitions, and WHERE must filter merged rows, not the parts before merging.
		"do_not_merge_across_partitions_select_final": 1,
		"optimize_move_to_prewhere_if_final":          0,
	}), cancel
}

// scanRow scans one row (or the totals row) via scan into fresh values of the column scan types.
func scanRow(scan func(dest ...any) error, types []driver.ColumnType, cq *compiled) ([]any, error) {
	dest := make([]any, len(types))
	for i, t := range types {
		dest[i] = reflect.New(t.ScanType()).Interface()
	}
	if err := scan(dest...); err != nil {
		return nil, err
	}
	row := make([]any, len(dest))
	for i, d := range dest {
		row[i] = normalize(reflect.ValueOf(d).Elem().Interface(), cq.interval, cq.loc)
	}
	return row, nil
}

// normalize turns a scanned ClickHouse value into a JSON-friendly value.
func normalize(v any, interval string, loc *time.Location) any {
	switch v := v.(type) {
	case time.Time:
		if interval == "hour" {
			return v.In(loc).Format(time.RFC3339)
		}
		return v.Format(dateLayout) // Date buckets come back as midnight UTC
	case string:
		return strings.TrimRight(v, "\x00") // FixedString padding
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil
		}
	}
	return v
}
