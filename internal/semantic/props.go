package semantic

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// Numeric custom properties: sum:props.<key> and avg:props.<key> read the property as a number
// (toFloat64OrNull; values that are no finite number are skipped). Props are strings, so these are the only numeric
// reads of them, and only these two aggregates.
const (
	propSumPrefix = "sum:" + propsPrefix
	propAvgPrefix = "avg:" + propsPrefix
)

// propNumber is the trusted per-row number of prop key (validated by sites.PropKeyRe, so it is safe as a SQL string
// literal): NULL where the value is no finite number.
func propNumber(key string) string {
	v := "toFloat64OrNull(props['" + key + "'])"
	return "if(isFinite(" + v + "), " + v + ", NULL)"
}

// propMetric resolves sum:props.<key> and avg:props.<key>; ok is false for anything else or an invalid key.
func propMetric(id string) (Metric, bool) {
	sum := strings.HasPrefix(id, propSumPrefix)
	key, found := strings.CutPrefix(id, propSumPrefix)
	if !found {
		key, found = strings.CutPrefix(id, propAvgPrefix)
	}
	if !found || !sites.PropKeyRe.MatchString(key) {
		return Metric{}, false
	}
	const perAction = " Per action: not combinable with visit-level metrics or dimensions."
	m := Metric{ID: id, Unit: UnitRatio, GoodDirection: GoodNeutral, Class: ClassAggregate}
	if sum {
		m.Name, m.Description = "Sum of "+key, "Sum of the numeric custom property "+key+"."
		m.Details = "Adds up the property on every action that carries a number in it; other values are skipped." + perAction
		m.expr = "ifNull(round(sum(" + propNumber(key) + "), 2), 0)"
	} else {
		m.Name, m.Description = "Average of "+key, "Average of the numeric custom property "+key+"."
		m.Details = "Mean over the actions that carry a number in the property; null when none does." + perAction
		m.expr = "ifNull(round(avg(" + propNumber(key) + "), 2), nan)"
	}
	return m, true
}

// metric resolves a static catalog metric or a numeric prop metric (not goal or calculated metrics).
func (c *Catalog) metric(id string) (Metric, bool) {
	if m, ok := c.metricByID[id]; ok {
		return m, true
	}
	return propMetric(id)
}

// KnownMetric reports whether id is a metric a query can name, apart from calculated metrics: a catalog metric,
// a numeric prop metric or a goal metric id (goal:<id>:<kind>; whether the goal exists is decided per query).
func (c *Catalog) KnownMetric(id string) bool {
	if _, ok := c.metric(id); ok {
		return true
	}
	_, _, ok := parseGoalMetric(id)
	return ok
}

// ValidateSpec checks the metric and dimension ids of a saved query (dashboard widget, saved report) as a query
// resolves them: KnownMetric or calc:<id> (whether that goal or calculated metric exists is decided per query), and
// catalog, props.<key> and visit_props.<key> dimensions; visitor-level dimensions only with visitorLevel. Errors wrap
// ErrInvalidQuery.
func (c *Catalog) ValidateSpec(metrics, dimensions []string, visitorLevel bool) error {
	for _, id := range metrics {
		n, isCalc := strings.CutPrefix(id, sites.CalcPrefix)
		if _, err := strconv.ParseUint(n, 10, 63); !c.KnownMetric(id) && (!isCalc || err != nil) {
			return invalid("unknown metric %q", id)
		}
	}
	for _, id := range dimensions {
		if d, _, ok := c.dimension(id); !ok || (!visitorLevel && d.Sensitivity == SensitivityVisitor) {
			return invalid("dimension %q is unknown or visitor-level", id)
		}
	}
	return nil
}

// PropKey is a custom property key seen on actions.
type PropKey struct {
	Key    string `json:"key" doc:"Property key, e.g. plan; query it as props.<key> (dimension) or sum:/avg:props.<key> (metrics)."`
	Events uint64 `json:"events" doc:"Actions in the window that carried it."`
}

// Prop key discovery bounds.
const (
	PropKeysDays  = 30
	PropKeysLimit = 50
)

// reservedProps are props the tracking extensions write (event package); they have catalog dimensions of their own.
var reservedProps = []string{"status", "search", "search_cat", "search_count"}

// PropKeysFunc lists prop keys (Engine.PropKeys); querylimit wraps it.
type PropKeysFunc func(ctx context.Context, s Scope, siteID uint32, eventName string) ([]PropKey, error)

// PropKeys lists the custom property keys of a site's pageviews and custom events in the last PropKeysDays days,
// most used first (at most PropKeysLimit); with eventName only those of that custom event.
func (e *Engine) PropKeys(ctx context.Context, s Scope, siteID uint32, eventName string) ([]PropKey, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if s.OrgID == 0 || !slices.Contains(s.SiteIDs, siteID) {
		return nil, fmt.Errorf("semantic: site %d is outside the authorized scope", siteID)
	}
	if s.RowFilter != nil { // keys of other subjects' actions
		return nil, errors.New("semantic: this scope has a row filter, which property keys cannot apply")
	}
	if len(eventName) > maxValueLen {
		return nil, invalid("event name must be at most %d bytes", maxValueLen)
	}
	rows := "type IN ('pageview', 'event')"
	args := []any{s.OrgID, siteID, time.Now().Add(-PropKeysDays * 24 * time.Hour)}

	if eventName != "" {
		rows = "type = 'event' AND name = ?"
		args = append(args, eventName)
	}
	if err := e.cat.checkClasses(s, Query{Filters: []Filter{{Dimension: "event_name", Op: "eq", Values: []string{eventName}}}}); eventName != "" && err != nil {
		return nil, err // the props of subscription events while commerce is denied
	}
	hidden := reservedProps
	if slices.Contains(s.DeniedClasses, ClassErrorText) { // props.message and the like: refused as error_text, so not offered
		hidden = slices.Concat(reservedProps, errorProps)
	}
	sql := "SELECT k, count() AS n FROM events ARRAY JOIN mapKeys(props) AS k WHERE org_id = ? AND site_id = ? AND ts >= ? AND " +
		rows + " AND k NOT IN ('" + strings.Join(hidden, "', '") + "') GROUP BY k ORDER BY n DESC, k LIMIT " + fmt.Sprint(PropKeysLimit)
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	out := []PropKey{}
	err := e.scanRows(ctx, sql, args, func(scan func(...any) error) error {
		var k PropKey
		if err := scan(&k.Key, &k.Events); err != nil {
			return err
		}
		out = append(out, k)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("prop keys: %w", err)
	}
	return out, nil
}
