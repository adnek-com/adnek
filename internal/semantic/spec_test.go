package semantic

import (
	"errors"
	"testing"
)

// TestValidateSpec: saved queries accept every metric and dimension a query resolves (prop metrics, goal and
// calculated metric ids, visit_props) and refuse unknown ids and, without visitorLevel, visitor-level dimensions.
func TestValidateSpec(t *testing.T) {
	c := DefaultCatalog()
	ok := []string{"visits", "sum:props.amount", "avg:props.amount", "goal:7:conversions", "calc:12"}
	if err := c.ValidateSpec(ok, []string{"country", "props.plan", "visit_props.plan"}, false); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		metrics, dims []string
		visitor       bool
	}{
		"unknown metric":    {metrics: []string{"nope"}},
		"calc without id":   {metrics: []string{"calc:x"}},
		"odd props id":      {metrics: []string{"visits"}, dims: []string{"fooprops.x"}},
		"visitor-level":     {metrics: []string{"visits"}, dims: []string{"user_id"}},
		"unknown dimension": {metrics: []string{"visits"}, dims: []string{"nope"}},
		"bad prop key":      {metrics: []string{"visits"}, dims: []string{"props.a b"}},
	} {
		if err := c.ValidateSpec(tc.metrics, tc.dims, tc.visitor); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", name, err)
		}
	}
	if err := c.ValidateSpec([]string{"visits"}, []string{"user_id"}, true); err != nil {
		t.Errorf("visitor-level with visitorLevel: %v", err)
	}
}
