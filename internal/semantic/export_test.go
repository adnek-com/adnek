package semantic

import "context"

// UsesRollup reports whether e would read q from the daily rollup now (rollup_integration_test.go).
func UsesRollup(ctx context.Context, e *Engine, orgID uint32, q Query) bool {
	cq, err := e.cat.compile(orgID, q, nil, nil)
	return err == nil && e.rollup(ctx, e.cat, orgID, q, cq) != nil
}
