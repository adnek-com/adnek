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

	"github.com/adnek-com/adnek/internal/sites"
)

var classes = []string{ClassAggregate, ClassVisitor, ClassCommerce, ClassErrorText}

// TestCatalogClasses: every metric and dimension has a data class (MCP concept §6.4), visitor-level dimensions are
// class visitor, and the commerce and error_text fields are the ones an org denying those classes expects.
func TestCatalogClasses(t *testing.T) {
	c := DefaultCatalog()
	got := map[string]string{}
	for _, m := range c.Metrics() {
		if !slices.Contains(classes, m.Class) {
			t.Errorf("metric %s: class %q, want one of %v", m.ID, m.Class, classes)
		}
		got[m.ID] = m.Class
	}
	for _, d := range c.Dimensions() {
		if !slices.Contains(classes, d.Class) {
			t.Errorf("dimension %s: class %q, want one of %v", d.ID, d.Class, classes)
		}
		if (d.Sensitivity == SensitivityVisitor) != (d.Class == ClassVisitor) {
			t.Errorf("dimension %s: sensitivity %q but class %q", d.ID, d.Sensitivity, d.Class)
		}
		got[d.ID] = d.Class
	}
	for id, want := range map[string]string{
		"visits": ClassAggregate, "exceptions": ClassAggregate, "page": ClassAggregate, "user_id": ClassVisitor,
		"revenue": ClassCommerce, "orders": ClassCommerce, "refunds": ClassCommerce, "refunded_revenue": ClassCommerce,
		"average_order_value": ClassCommerce, "products_sold": ClassCommerce, "product_sku": ClassCommerce,
		"exception_type": ClassErrorText, "exception_route": ClassErrorText, "exception_fingerprint": ClassAggregate,
		"exception_release": ClassErrorText, "exception_env": ClassErrorText, "exception_source": ClassAggregate,
	} {
		if got[id] != want {
			t.Errorf("%s: class %q, want %q", id, got[id], want)
		}
	}
	for id, want := range map[string]string{"goal:3:revenue": ClassCommerce, "goal:3:conversions": ClassAggregate,
		"sum:props.price": ClassAggregate, "calc:1": ""} {
		if c := c.metricClass(id); c != want {
			t.Errorf("metricClass(%s) = %q, want %q", id, c, want)
		}
	}
	calc := CalculatedMetrics([]sites.CalculatedMetric{{ID: 1, MetricA: "pageviews", MetricB: "visits"},
		{ID: 2, MetricA: "revenue", MetricB: "visits"}, {ID: 3, MetricA: "visits", MetricB: "goal:4:revenue"}})
	if calc[0].Class != ClassAggregate || calc[1].Class != ClassCommerce || calc[2].Class != ClassCommerce {
		t.Errorf("calculated metric classes = %q %q %q, want aggregate commerce commerce", calc[0].Class, calc[1].Class, calc[2].Class)
	}
}

func TestScopeDeniedClasses(t *testing.T) {
	c := DefaultCatalog()
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}, DeniedClasses: []string{ClassCommerce, ClassErrorText}}
	base := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{"visits"}}
	for name, mod := range map[string]func(q *Query){
		"commerce metric":        func(q *Query) { q.Metrics = append(q.Metrics, "revenue") },
		"goal revenue":           func(q *Query) { q.Metrics = []string{"goal:2:revenue"} },
		"commerce dimension":     func(q *Query) { q.Dimensions = []string{"product_name"} },
		"commerce filter":        func(q *Query) { q.Filters = []Filter{{Dimension: "product_sku", Op: "eq", Values: []string{"x"}}} },
		"error_text dimension":   func(q *Query) { q.Dimensions = []string{"exception_type"} },
		"error_text filter only": func(q *Query) { q.Filters = []Filter{{Dimension: "exception_route", Op: "eq", Values: []string{"/a"}}} },
		// The exception's text also lives in its reserved props: props.message must not read what exception_type cannot.
		"exception message prop": func(q *Query) { q.Dimensions = []string{"props.message"} },
		"exception route filter": func(q *Query) {
			q.Filters = []Filter{{Dimension: "props.route", Op: "contains", Values: []string{"/"}}}
		},
		"exception release visit": func(q *Query) { q.Dimensions = []string{"visit_props.release"} },
		"exception env prop":      func(q *Query) { q.Dimensions = []string{"props.env"} },
		// Subscription events are commerce (get_subscriptions): their names cannot be selected through event_name.
		"subscription event": func(q *Query) {
			q.Filters = []Filter{{Dimension: "event_name", Op: "eq", Values: []string{"subscription_renewed"}}}
		},
		"subscription event in": func(q *Query) {
			q.Filters = []Filter{{Dimension: "event_name", Op: "in", Values: []string{"signup", "trial_started"}}}
		},
		"subscription substring": func(q *Query) {
			q.Filters = []Filter{{Dimension: "event_name", Op: "contains", Values: []string{"refund"}}}
		},
		"subscription prefix": func(q *Query) {
			q.Filters = []Filter{{Dimension: "event_name", Op: "starts_with", Values: []string{"subscr"}}}
		},
	} {
		q := base
		mod(&q)
		if err := c.check(s, q); !errors.Is(err, ErrClassDenied) || !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: check = %v, want ErrClassDenied (an invalid query)", name, err)
		}
		if err := c.check(Scope{OrgID: 1, SiteIDs: []uint32{1}}, q); err != nil {
			t.Errorf("%s without denied classes: %v", name, err)
		}
	}
	ok := base
	ok.Metrics, ok.Dimensions = []string{"visits", "exceptions", "goal:2:conversions"}, []string{"exception_fingerprint", "channel", "props.plan", "event_name"}
	ok.Filters = []Filter{{Dimension: "event_name", Op: "not_in", Values: []string{"subscription_started"}},
		{Dimension: "event_name", Op: "eq", Values: []string{"signup"}}}
	if err := c.check(s, ok); err != nil {
		t.Errorf("aggregate fields: %v", err)
	}
	if got := c.classes(ok); !slices.Equal(got, []string{ClassAggregate}) {
		t.Errorf("classes of aggregate fields = %v", got)
	}
	if got := c.classes(Query{Metrics: []string{"revenue"}, Dimensions: []string{"props.message"}}); !slices.Equal(got, []string{ClassCommerce, ClassErrorText}) {
		t.Errorf("classes of revenue by props.message = %v", got)
	}

	// An event_name breakdown leaves the subscription events out while commerce is denied (and only then).
	if q := s.withoutSubscriptions(Query{Dimensions: []string{"event_name"}}); len(q.Filters) != 1 || q.Filters[0].Op != "not_in" {
		t.Errorf("event_name breakdown under denied commerce: filters %v", q.Filters)
	}
	if q := (Scope{}).withoutSubscriptions(Query{Dimensions: []string{"event_name"}}); len(q.Filters) != 0 {
		t.Errorf("event_name breakdown without restrictions: filters %v", q.Filters)
	}

	// Retention of subscription renewals counts commerce events.
	r := RetentionQuery{From: "2026-01-05", To: "2026-01-11", Return: RetentionCondition{Type: RetentionEvent, Value: "subscription_renewed"}}
	if _, err := NewEngine(&fakeConn{}, c, time.Second).Retention(context.Background(), s, r); !errors.Is(err, ErrClassDenied) {
		t.Errorf("retention of subscription renewals without commerce: %v", err)
	}

	// A calculated metric over revenue: denied through its operand before anything runs.
	conn := &fakeConn{}
	e := NewEngine(conn, c, time.Second)
	e.UseCalculatedMetrics(calcList{{ID: 7, Name: "Revenue per visitor", Op: sites.CalcRatio, MetricA: "revenue", MetricB: "visitors"}}, 0)
	q := base
	q.Metrics = []string{"calc:7"}
	if _, err := e.Run(context.Background(), s, q); !errors.Is(err, ErrClassDenied) || conn.gotSQL != "" {
		t.Fatalf("Run(calc over revenue) = %v (sql %q), want ErrClassDenied before any SQL", err, conn.gotSQL)
	}
}

func TestScopeMaxRange(t *testing.T) {
	c := DefaultCatalog()
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}, MaxRangeDays: 31}
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{"visits"}}
	if err := c.check(s, q); err != nil {
		t.Fatalf("31 days: %v", err)
	}
	q.To = "2026-02-01"
	if err := c.check(s, q); !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), "31 days") {
		t.Fatalf("32 days: %v, want the 31 day limit", err)
	}
	// The comparison period is a query of its own: it is held to the limit too.
	e := NewEngine(&fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[uint64]()}}}}, c, time.Second)
	q.To, q.CompareFrom, q.CompareTo = "2026-01-31", "2025-01-01", "2025-12-31"
	if _, err := e.Run(context.Background(), s, q); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("comparison over a year: %v, want the limit", err)
	}
	// The analyses outside Run check it as well.
	if _, err := e.Paths(context.Background(), s, PathsQuery{From: "2026-01-01", To: "2026-03-01"}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("Paths over 60 days: %v, want the limit", err)
	}
	// Retention shows the follow-up periods after the range: they count towards the limit.
	r := RetentionQuery{From: "2026-01-05", To: "2026-01-11", Granularity: RetentionWeek, Periods: 8}
	if _, err := e.Retention(context.Background(), s, r); !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), "31 days") {
		t.Errorf("Retention of 1 week + 8 follow-up weeks: %v, want the 31 day limit", err)
	}
}

// TestPropKeysHideErrorText: the reserved exception props are not offered as keys while error_text is denied.
func TestPropKeysHideErrorText(t *testing.T) {
	conn := &fakeConn{rows: &fakeRows{}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	_, _ = e.PropKeys(context.Background(), Scope{OrgID: 1, SiteIDs: []uint32{1}, DeniedClasses: []string{ClassErrorText}}, 1, "")
	if !strings.Contains(conn.gotSQL, "'message'") || !strings.Contains(conn.gotSQL, "'route'") {
		t.Errorf("error_text denied: the exception props are listed: %s", conn.gotSQL)
	}
	_, _ = e.PropKeys(context.Background(), Scope{OrgID: 1, SiteIDs: []uint32{1}}, 1, "")
	if strings.Contains(conn.gotSQL, "'message'") {
		t.Errorf("unrestricted: the exception props are hidden: %s", conn.gotSQL)
	}
}

// TestScopeRowFilter: a scope's row filter is part of every query Run compiles, and no query argument removes or
// widens it; analyses that cannot apply it refuse to run.
func TestScopeRowFilter(t *testing.T) {
	conn := &fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[uint64]()}}, data: [][]any{{uint64(1)}}}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	s := Scope{OrgID: 1, SiteIDs: []uint32{1}, RowFilter: &RowFilter{Dimension: "props.customer_id", Value: "c-42"}}
	for name, q := range map[string]Query{
		"no filter":       {},
		"other value":     {Filters: []Filter{{Dimension: "props.customer_id", Op: "eq", Values: []string{"c-7"}}}},
		"negated":         {Filters: []Filter{{Dimension: "props.customer_id", Op: "neq", Values: []string{"c-42"}}}},
		"in with another": {Filters: []Filter{{Dimension: "props.customer_id", Op: "in", Values: []string{"c-42", "c-7"}}}},
	} {
		q.SiteIDs, q.From, q.To, q.Metrics = []uint32{1}, "2026-01-01", "2026-01-31", []string{"visits"}
		conn.gotSQL, conn.gotArgs, conn.rows.i = "", nil, 0
		if _, err := e.Run(context.Background(), s, q); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(conn.gotSQL, "props[?] = ?") || !slices.Contains(conn.gotArgs, any("c-42")) {
			t.Errorf("%s: the row filter is missing: %s %v", name, conn.gotSQL, conn.gotArgs)
		}
		if len(q.Filters) > 1 {
			t.Errorf("%s: Run changed the caller's filters", name)
		}
	}
	if _, err := e.Experiments(context.Background(), s, ExperimentsQuery{From: "2026-01-01", To: "2026-01-31", GoalID: 1}); err == nil {
		t.Error("Experiments ran under a row filter it cannot apply")
	}
	if _, err := e.PropKeys(context.Background(), s, 1, ""); err == nil {
		t.Error("PropKeys ran under a row filter")
	}
	if _, err := e.Paths(context.Background(), s, PathsQuery{From: "2026-01-01", To: "2026-01-31"}); err == nil {
		t.Error("Paths ran without the row filter among its filters")
	}
}

// TestRunNotesClasses: Run records the data classes of what it compiled on the context's Cost (mcp.tool_called).
func TestRunNotesClasses(t *testing.T) {
	conn := &fakeConn{rows: &fakeRows{types: []driver.ColumnType{fakeCol{t: reflect.TypeFor[float64]()}, fakeCol{t: reflect.TypeFor[uint64]()}}}}
	e := NewEngine(conn, DefaultCatalog(), time.Second)
	ctx, cost := WithCost(context.Background())
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{"revenue", "visits"}}
	if _, err := e.Run(ctx, Scope{OrgID: 1, SiteIDs: []uint32{1}}, q); err != nil {
		t.Fatal(err)
	}
	if got := cost.Classes(); !slices.Equal(got, []string{ClassAggregate, ClassCommerce}) {
		t.Errorf("classes = %v, want aggregate and commerce", got)
	}
}
