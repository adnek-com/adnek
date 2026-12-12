package semantic

import (
	"errors"
	"fmt"
	"slices"
)

// Dimension sensitivities.
const (
	// SensitivityAggregate dimensions describe groups of visits (page, channel, country, ...).
	SensitivityAggregate = "aggregate"
	// SensitivityVisitor dimensions identify single visitors or visits (visitor_id, session_id, user_id, later IP
	// prefixes): they compile only with Scope.VisitorLevel, i.e. visits:read on every queried site.
	SensitivityVisitor = "visitor"
)

// ErrVisitorLevel is returned by Engine.Run when a query uses a visitor-level dimension (as dimension or filter)
// without Scope.VisitorLevel. REST and MCP answer it like a denied visits:read (403 visitor_data).
var ErrVisitorLevel = errors.New("visitor-level data needs the visits:read permission on every queried site")

// Scope is what an authorized caller may query: one org, the sites it was authorized for and whether it holds
// visits:read on all of them. REST and MCP build it only after their authz checks (api.querySites, mcpserver
// sites); Engine.Run enforces it on every query, so a handler cannot widen a query beyond its checks.
type Scope struct {
	OrgID        uint32
	SiteIDs      []uint32 // the authorized sites; every site of the query must be one of them
	VisitorLevel bool     // visits:read on every site in SiteIDs (authz.VisitorLevel)
}

// check rejects queries outside s: other sites, or visitor-level fields without s.VisitorLevel.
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
	return nil
}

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
