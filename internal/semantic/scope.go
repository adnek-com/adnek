package semantic

import (
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Dimension sensitivities.
const (
	// SensitivityAggregate dimensions describe groups of visits (page, channel, country, ...).
	SensitivityAggregate = "aggregate"
	// SensitivityVisitor dimensions identify single visitors or visits (visitor_id, session_id, user_id, later IP
	// prefixes): they compile only with Scope.VisitorLevel, i.e. visits:read on every queried site.
	SensitivityVisitor = "visitor"
)

// Data classes of metrics and dimensions (MCP concept §6.4). They are restrictions, not permissions: an MCP client
// whose organization (org_policies.mcp_deny_classes) or credential (restrictions.deny_classes) denies a class cannot
// query a metric or dimension of it (Scope.DeniedClasses). REST and the web UI are unchanged.
const (
	ClassAggregate = "aggregate"  // counts, rates and breakdowns
	ClassVisitor   = "visitor"    // identifies single visitors or visits (= SensitivityVisitor)
	ClassCommerce  = "commerce"   // orders, revenue, refunds, products, subscriptions
	ClassErrorText = "error_text" // text of reported errors: messages, stack traces, type names, routes
)

// ErrVisitorLevel is returned by Engine.Run when a query uses a visitor-level dimension (as dimension or filter)
// without Scope.VisitorLevel. REST and MCP answer it like a denied visits:read (403 visitor_data).
var ErrVisitorLevel = errors.New("visitor-level data needs the visits:read permission on every queried site")

// ErrClassDenied is returned for a query that uses a metric or dimension of a class in Scope.DeniedClasses. It wraps
// ErrInvalidQuery, so callers show its message (what to leave out) like other invalid queries.
var ErrClassDenied = fmt.Errorf("%w: data class not allowed", ErrInvalidQuery)

// RowFilter pins every query of a scope to one value of a dimension (embed tokens, MCP concept §6.6): Engine.Run adds
// it as an eq filter, and no argument of the query can remove or widen it (filters are ANDed).
type RowFilter struct {
	Dimension string
	Value     string
}

// Scope is what an authorized caller may query: one org, the sites it was authorized for and whether it holds
// visits:read on all of them. REST and MCP build it only after their authz checks (api.querySites, mcpserver
// sites); Engine.Run enforces it on every query, so a handler cannot widen a query beyond its checks.
type Scope struct {
	OrgID        uint32
	SiteIDs      []uint32 // the authorized sites; every site of the query must be one of them
	VisitorLevel bool     // visits:read on every site in SiteIDs (authz.VisitorLevel)
	// MCP restrictions (concept §6.3/§6.4), zero for REST and the web UI.
	DeniedClasses []string   // data classes no metric or dimension of the query may have
	MaxRangeDays  int        // longest period a query may cover; 0 = the engine's limit
	RowFilter     *RowFilter // nil = none
}

// check rejects queries outside s: other sites, visitor-level fields without s.VisitorLevel, fields of a denied
// class, periods over s.MaxRangeDays, and queries without s.RowFilter among their filters (Engine.Run adds it; the
// other analyses must get it from their caller, so they fail closed).
func (c *Catalog) check(s Scope, q Query) error {
	if s.OrgID == 0 && len(q.SiteIDs) > 0 { // without sites, compile reports the missing site_ids
		return errors.New("semantic: query without an org scope")
	}
	for _, id := range q.SiteIDs {
		if !slices.Contains(s.SiteIDs, id) {
			return fmt.Errorf("semantic: site %d is outside the authorized scope", id)
		}
	}
	if !s.VisitorLevel && c.VisitorLevel(q) {
		return ErrVisitorLevel
	}
	if err := c.checkClasses(s, q); err != nil {
		return err
	}
	if s.MaxRangeDays > 0 && q.From != "" {
		if _, _, _, _, err := parsePeriod(q.From, q.To, q.Timezone, s.MaxRangeDays); err != nil {
			return err
		}
	}
	if f := s.RowFilter; f != nil && !slices.ContainsFunc(q.Filters, f.matches) {
		return errors.New("semantic: this scope has a row filter, which this analysis cannot apply")
	}
	return nil
}

func (f *RowFilter) matches(g Filter) bool {
	return g.Dimension == f.Dimension && g.Op == "eq" && len(g.Values) == 1 && g.Values[0] == f.Value
}

// withRowFilter returns q with s's row filter added (once) to its filters.
func (s Scope) withRowFilter(q Query) Query {
	if f := s.RowFilter; f != nil && !slices.ContainsFunc(q.Filters, f.matches) {
		q.Filters = append(slices.Clone(q.Filters), Filter{Dimension: f.Dimension, Op: "eq", Values: []string{f.Value}})
	}
	return q
}

// checkClasses rejects metric and dimension ids of q whose class s denies. Calculated metric ids have no class of
// their own: Engine.Run checks their operands.
func (c *Catalog) checkClasses(s Scope, q Query) error {
	if len(s.DeniedClasses) == 0 {
		return nil
	}
	deny := func(kind, id, class string) error {
		if slices.Contains(s.DeniedClasses, class) {
			return fmt.Errorf("%w: %s %s is %s data, which this organization or credential does not allow; leave it out", ErrClassDenied, kind, id, class)
		}
		return nil
	}
	for _, id := range q.Metrics {
		if err := deny("metric", id, c.metricClass(id)); err != nil {
			return err
		}
	}
	for _, id := range append(slices.Clone(q.Dimensions), filterDims(q.Filters)...) {
		if d, _, ok := c.dimension(id); ok {
			if err := deny("dimension", id, d.Class); err != nil {
				return err
			}
		}
	}
	return nil
}

// metricClass is the data class of metric id: a catalog metric's, commerce for goal revenue, aggregate for other goal
// and prop metrics; "" for anything else (calculated metrics, unknown ids).
func (c *Catalog) metricClass(id string) string {
	if m, ok := c.metricByID[id]; ok {
		return m.Class
	}
	if _, kind, ok := parseGoalMetric(id); ok {
		if kind == goalRevenue {
			return ClassCommerce
		}
		return ClassAggregate
	}
	if m, ok := propMetric(id); ok {
		return m.Class
	}
	return ""
}

// defaultCatalog classifies the operands of calculated metrics (CalculatedMetrics).
var defaultCatalog = sync.OnceValue(DefaultCatalog)

// VisitorLevel reports whether q groups or filters by a visitor-level dimension (visits:read, audited as a
// visitor-data access by the caller).
func (c *Catalog) VisitorLevel(q Query) bool {
	ids := slices.Clone(q.Dimensions)
	for _, f := range q.Filters {
		ids = append(ids, f.Dimension)
	}
	for _, id := range ids {
		if d, _, ok := c.dimension(id); ok && d.Sensitivity == SensitivityVisitor {
			return true
		}
	}
	return false
}

// DimensionsFor lists the dimensions a caller sees in the catalog: visitor-level ones only with visitorLevel
// (visits:read on at least one site), so clients never learn of fields they cannot query.
func (c *Catalog) DimensionsFor(visitorLevel bool) []Dimension {
	return slices.DeleteFunc(c.Dimensions(), func(d Dimension) bool {
		return !visitorLevel && d.Sensitivity == SensitivityVisitor
	})
}
