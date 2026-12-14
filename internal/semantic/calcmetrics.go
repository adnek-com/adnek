package semantic

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// CalcSource loads an org's calculated metrics (sites.CalculatedMetric).
type CalcSource interface {
	ListCalculatedMetrics(ctx context.Context, orgID uint32) ([]sites.CalculatedMetric, error)
}

// calcSpec is a calculated metric resolved for one query: its operands are resolved like top-level metrics and
// compiled in the same mode, then combined in SQL (calcSQL).
type calcSpec struct {
	op, format string
	a, b       Metric
}

// sql combines the compiled operand expressions a and b. A ratio over a zero denominator is nan (null in results).
func (s *calcSpec) sql(a, b string) string {
	digits, scale := "2", ""
	if s.format == sites.CalcPercent {
		digits = "1"
		if s.op == sites.CalcRatio {
			scale = "100 * "
		}
	}
	if s.op == sites.CalcDifference {
		return "round(toFloat64(" + a + ") - toFloat64(" + b + "), " + digits + ")"
	}
	return "ifNull(round(" + scale + "toFloat64(" + a + ") / nullIf(toFloat64(" + b + "), 0), " + digits + "), nan)"
}

// calcUnit maps a calculated metric format to its unit.
func calcUnit(format string) string {
	switch format {
	case sites.CalcPercent:
		return UnitPercent
	case sites.CalcCurrency:
		return UnitCurrency
	}
	return UnitRatio
}

// CalculatedMetrics returns the catalog entries of an org's calculated metrics (id calc:<id>).
func CalculatedMetrics(list []sites.CalculatedMetric) []Metric {
	out := make([]Metric, len(list))
	for i, m := range list {
		sym := " ÷ "
		if m.Op == sites.CalcDifference {
			sym = " − "
		}
		class := ClassAggregate // the class of an operand that is not aggregate (Engine.Run checks both)
		for _, op := range []string{m.MetricB, m.MetricA} {
			if c := defaultCatalog().metricClass(op); c != "" && c != ClassAggregate {
				class = c
			}
		}
		out[i] = Metric{
			ID: m.MetricID(), Name: m.Name, Unit: calcUnit(m.Format), GoodDirection: GoodNeutral, Class: class,
			Description: "Calculated: " + m.MetricA + sym + m.MetricB + ".",
			Details: "A calculated metric of this organization: " + m.Op + " of " + m.MetricA + " and " + m.MetricB +
				", computed per row from the two metrics in the same query (a ratio is null where " + m.MetricB + " is 0).",
		}
	}
	return out
}

// session reports whether m forces session mode (a visit-level metric, or a calculated metric over one).
func (m Metric) forcesSession() bool {
	if m.calc != nil {
		return m.calc.a.forcesSession() || m.calc.b.forcesSession()
	}
	return m.session()
}

// perVisitForm reports whether m can be counted in session mode.
func (m Metric) perVisitForm() bool {
	if m.calc != nil {
		return m.calc.a.perVisitForm() && m.calc.b.perVisitForm()
	}
	return m.sessionExpr != "" || m.goal != nil
}

// calcByID returns the calculated metric of id calc:<n> among list; isCalc is false for other ids.
func calcByID(id string, list []sites.CalculatedMetric) (m sites.CalculatedMetric, isCalc bool, err error) {
	rest, found := strings.CutPrefix(id, sites.CalcPrefix)
	if !found {
		return m, false, nil
	}
	n, perr := strconv.ParseInt(rest, 10, 64)
	i := slices.IndexFunc(list, func(c sites.CalculatedMetric) bool { return c.ID == n })
	if perr != nil || i < 0 {
		return m, true, invalid("unknown calculated metric %q (see get_catalog)", id)
	}
	return list[i], true, nil
}

// withOperands returns the metric ids of q with the operands of its calculated metrics added, for the checks that
// look at metric ids before compiling (goals to load, currencies).
func withOperands(ids []string, list []sites.CalculatedMetric) []string {
	out := slices.Clone(ids)
	for _, id := range ids {
		if m, ok, err := calcByID(id, list); ok && err == nil {
			out = append(out, m.MetricA, m.MetricB)
		}
	}
	return out
}

// UseCalculatedMetrics makes calc:<id> metrics resolve against src, cached per org for ttl.
func (e *Engine) UseCalculatedMetrics(src CalcSource, ttl time.Duration) {
	e.calcs = newOrgCache(src.ListCalculatedMetrics, ttl)
}

// ForgetCalculatedMetrics drops the cached calculated metrics of an org (call after writing them).
func (e *Engine) ForgetCalculatedMetrics(orgID uint32) {
	if e.calcs != nil {
		e.calcs.forget(orgID)
	}
}

// calcsFor loads the calculated metrics q names: none without one; reloaded uncached once if q names an id the
// cache does not know.
func (e *Engine) calcsFor(ctx context.Context, orgID uint32, q Query) ([]sites.CalculatedMetric, error) {
	if e.calcs == nil || !slices.ContainsFunc(q.Metrics, func(id string) bool { return strings.HasPrefix(id, sites.CalcPrefix) }) {
		return nil, nil
	}
	list, err := e.calcs.get(ctx, orgID, false)
	if err != nil {
		return nil, err
	}
	for _, id := range q.Metrics {
		if _, ok, err := calcByID(id, list); ok && err != nil {
			return e.calcs.get(ctx, orgID, true)
		}
	}
	return list, nil
}
