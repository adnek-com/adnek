package semantic

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/event"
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
// it as an eq filter, and no argument of the query can remove or widen it (filters are ANDed). Dimension is a trusted
// custom property (props.srv_<key> or visit_props.srv_<key>); a visit in which an action carries another value of it
// belongs to no subject and is left out whole (mixedVisits, query.go).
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

type sinceKey struct{}

// WithSince returns ctx with the earliest time the fixed lookbacks without a period argument read from: a visitor or
// user profile (VisitLog.Visitor, VisitLog.User), one visit (VisitLog.Visit) and an exception group's counts and first
// release (Engine.Exception, Engine.ErrorGroups). MCP sets it from the credential's max_range_days; REST and the web UI
// never do.
func WithSince(ctx context.Context, since time.Time) context.Context {
	return context.WithValue(ctx, sinceKey{}, since)
}

// SinceOf returns ctx's WithSince time; zero without one.
func SinceOf(ctx context.Context) time.Time {
	s, _ := ctx.Value(sinceKey{}).(time.Time)
	return s
}

// notBefore returns lo, or ctx's WithSince time when lo lies before it.
func notBefore(ctx context.Context, lo time.Time) time.Time {
	if s := SinceOf(ctx); lo.Before(s) {
		return s
	}
	return lo
}

// check rejects queries outside s: other sites, visitor-level fields without s.VisitorLevel, fields of a denied
// class, periods over s.MaxRangeDays, and under s.RowFilter every query Engine.Run did not prepare (withRowFilter):
// only compile leaves out other subjects' visits (mixedVisits), so the other analyses fail closed.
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
	if f := s.RowFilter; f != nil && (q.rowFilter == nil || *q.rowFilter != *f) {
		return errors.New("semantic: this scope has a row filter, which this analysis cannot apply")
	}
	return nil
}

func (f *RowFilter) matches(g Filter) bool {
	return g.Dimension == f.Dimension && g.Op == "eq" && len(g.Values) == 1 && g.Values[0] == f.Value
}

// withRowFilter returns q with s's row filter added (once) to its filters and marked for compile.
func (s Scope) withRowFilter(q Query) Query {
	f := s.RowFilter
	if f == nil {
		return q
	}
	if !slices.ContainsFunc(q.Filters, f.matches) {
		q.Filters = append(slices.Clone(q.Filters), Filter{Dimension: f.Dimension, Op: "eq", Values: []string{f.Value}})
	}
	q.rowFilter = f
	return q
}

// CheckClasses rejects metrics, dimensions and filters of q that s's denied classes rule out (checkClasses), for the
// analyses whose callers pass filters but no Scope (visits log, error groups, recordings).
func (c *Catalog) CheckClasses(s Scope, q Query) error { return c.checkClasses(s, q) }

// checkClasses rejects metric and dimension ids of q whose class s denies, and with commerce denied event_name
// filters that select subscription events (selectsSubscriptions). Calculated metric ids have no class of their own:
// Engine.Run checks their operands. Custom properties (props.<key>, visit_props.<key>, sum:/avg:props.<key>) are
// classed by their key alone: aggregate, except the exception's text props (errorProps).
func (c *Catalog) checkClasses(s Scope, q Query) error {
	if len(s.DeniedClasses) == 0 {
		return nil
	}
	err := c.fieldClasses(q, func(kind, id, class string) error {
		if slices.Contains(s.DeniedClasses, class) {
			return fmt.Errorf("%w: %s %s is %s data, which this organization or credential does not allow; leave it out", ErrClassDenied, kind, id, class)
		}
		return nil
	})
	if err == nil && slices.Contains(s.DeniedClasses, ClassCommerce) && slices.ContainsFunc(q.Filters, selectsSubscriptions) {
		return fmt.Errorf("%w: the events %s are commerce data (subscriptions), which this organization or credential does not allow; leave them out",
			ErrClassDenied, strings.Join(event.SubscriptionEvents, ", "))
	}
	return err
}

// fieldClasses calls f with every metric and dimension of q (filters included) and its class; it stops at f's
// first error. Unknown ids and calculated metrics are skipped.
func (c *Catalog) fieldClasses(q Query, f func(kind, id, class string) error) error {
	for _, id := range q.Metrics {
		if class := c.metricClass(id); class != "" {
			if err := f("metric", id, class); err != nil {
				return err
			}
		}
	}
	for _, id := range append(slices.Clone(q.Dimensions), filterDims(q.Filters)...) {
		if d, _, ok := c.dimension(id); ok {
			if err := f("dimension", id, d.Class); err != nil {
				return err
			}
		}
	}
	return nil
}

// classes are the data classes q reads, sorted (the mcp.tool_called entry): its fields' and commerce for event_name
// filters that select subscription events.
func (c *Catalog) classes(q Query) []string {
	var out []string
	_ = c.fieldClasses(q, func(_, _, class string) error {
		if !slices.Contains(out, class) {
			out = append(out, class)
		}
		return nil
	})
	if slices.ContainsFunc(q.Filters, selectsSubscriptions) && !slices.Contains(out, ClassCommerce) {
		out = append(out, ClassCommerce)
	}
	slices.Sort(out)
	return out
}

// selectsSubscriptions reports whether f selects subscription events (event.SubscriptionEvents, commerce): an
// event_name filter with a positive op that matches one of their names.
func selectsSubscriptions(f Filter) bool {
	if f.Dimension != "event_name" {
		return false
	}
	return slices.ContainsFunc(f.Values, func(v string) bool {
		return slices.ContainsFunc(event.SubscriptionEvents, func(name string) bool {
			switch f.Op {
			case "eq", "in":
				return v == name
			case "contains":
				return strings.Contains(name, v)
			case "starts_with":
				return strings.HasPrefix(name, v)
			}
			return false
		})
	})
}

// withoutSubscriptions returns q with the subscription events left out of its event_name breakdown when s denies
// commerce: the breakdown would list their counts by name.
func (s Scope) withoutSubscriptions(q Query) Query {
	if !slices.Contains(s.DeniedClasses, ClassCommerce) || !slices.Contains(q.Dimensions, "event_name") {
		return q
	}
	q.Filters = append(slices.Clone(q.Filters), Filter{Dimension: "event_name", Op: "not_in", Values: event.SubscriptionEvents})
	return q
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

// maxSharedVisits bounds the visits a row-filtered query leaves out as shared with other subjects (sharedVisits); with
// more the query fails closed. ponytail: they are bound into the SQL text; such visits come from people behind one
// address and browser (backend events get a visitor per subject, collector), so a handful per period is the norm.
const maxSharedVisits = 5000

// ErrSharedVisits is returned for a row-filtered query whose period has more than maxSharedVisits visits shared with
// other subjects. It wraps ErrInvalidQuery: a shorter period may work.
var ErrSharedVisits = fmt.Errorf("%w: too many visits in this period are shared with other subjects; query a shorter period", ErrInvalidQuery)

// sharedVisits returns, for a query Engine.Run prepared under a row filter (withRowFilter), the visits around its
// period (a day on each side, as compile reads them; active-user metrics from 30 days before) in which actions carry
// the subject's value and another value of the property: they belong to neither subject, so compile leaves them out entirely. Only their ids are read, as the
// organization and sites (the row policies, tenant.go, hide the other subjects' events from the subject's queries, so
// the shared visits could not be told apart there). nil without a row filter or for an invalid period (compile reports
// it).
func (e *Engine) sharedVisits(ctx context.Context, orgID uint32, q Query) ([]uint64, error) {
	f := q.rowFilter
	if f == nil {
		return nil, nil
	}
	key, err := rowFilterKey(f)
	if err != nil {
		return nil, err
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil || len(q.SiteIDs) == 0 || len(q.SiteIDs) > MaxSites {
		return nil, nil
	}
	lo := start.Add(-24 * time.Hour)
	if e.cat.activeQuery(q) { // compileActive reads up to 29 days before the period for its trailing windows
		lo = start.AddDate(0, 0, -activeLookback["a30"]-1)
	}
	scope, args := eventScope(orgID, q.SiteIDs, lo, end.Add(24*time.Hour))
	ctx = context.WithValue(ctx, tenantKey{}, tenant{org: orgID, sites: q.SiteIDs}) // without the subject
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	sql := "SELECT session_id FROM events WHERE " + scope + " AND props[?] != '' GROUP BY session_id " +
		"HAVING countIf(props[?] = ?) > 0 AND countIf(props[?] != ?) > 0 LIMIT " + strconv.Itoa(maxSharedVisits+1)
	var out []uint64
	err = e.scanRows(ctx, sql, append(args, key, key, f.Value, key, f.Value), func(scan func(...any) error) error {
		var id uint64
		if err := scan(&id); err != nil {
			return err
		}
		out = append(out, id)
		return nil
	})
	switch {
	case err != nil:
		return nil, fmt.Errorf("shared visits: %w", err)
	case len(out) > maxSharedVisits:
		return nil, ErrSharedVisits
	}
	return out, nil
}
