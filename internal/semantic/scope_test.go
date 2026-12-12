package semantic

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// withVisitorDim returns the default catalog plus a visitor-level dimension, as a future visits log would add.
func withVisitorDim() *Catalog {
	c := DefaultCatalog()
	d := Dimension{ID: "visitor_id", Name: "Visitor", Type: "string", column: "toString(visitor_id)", session: true, Sensitivity: SensitivityVisitor}
	c.dimensions = append(c.dimensions, d)
	c.dimByID[d.ID] = d
	return c
}

func TestCatalogSensitivity(t *testing.T) {
	for _, d := range DefaultCatalog().Dimensions() {
		if want := map[bool]string{true: SensitivityVisitor, false: SensitivityAggregate}[d.ID == "user_id"]; d.Sensitivity != want {
			t.Errorf("%s: sensitivity %q, want %q (user_id is the only visitor-level dimension)", d.ID, d.Sensitivity, want)
		}
	}
	c := withVisitorDim()
	has := func(ds []Dimension) bool {
		return slices.ContainsFunc(ds, func(d Dimension) bool { return d.ID == "visitor_id" })
	}
	if has(c.DimensionsFor(false)) || !has(c.DimensionsFor(true)) {
		t.Error("DimensionsFor must list visitor-level dimensions only with visitor-level access")
	}
}

func TestScopeGate(t *testing.T) {
	c := withVisitorDim()
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visits"}}
	byVisitor := q
	byVisitor.Dimensions = []string{"visitor_id"}
	filterVisitor := q
	filterVisitor.Filters = []Filter{{Dimension: "visitor_id", Op: "eq", Values: []string{"1"}}}
	other := q
	other.SiteIDs = []uint32{1, 2}

	agg := Scope{OrgID: 7, SiteIDs: []uint32{1}}
	vis := Scope{OrgID: 7, SiteIDs: []uint32{1}, VisitorLevel: true}
	for _, tc := range []struct {
		name string
		s    Scope
		q    Query
		want error // nil, ErrVisitorLevel, or errAny
	}{
		{"aggregate query", agg, q, nil},
		{"visitor dimension without visits:read", agg, byVisitor, ErrVisitorLevel},
		{"visitor filter without visits:read", agg, filterVisitor, ErrVisitorLevel},
		{"visitor dimension with visits:read", vis, byVisitor, nil},
		{"site outside scope", vis, other, errAny},
		{"no org", Scope{SiteIDs: []uint32{1}}, q, errAny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := c.check(tc.s, tc.q)
			switch {
			case errors.Is(tc.want, errAny) && err == nil, !errors.Is(tc.want, errAny) && !errors.Is(err, tc.want):
				t.Errorf("check = %v, want %v", err, tc.want)
			}
		})
	}
	if !c.VisitorLevel(filterVisitor) || c.VisitorLevel(q) {
		t.Error("VisitorLevel must report visitor-level filters only")
	}
}

var errAny = errors.New("any error")

func TestEngineRunEnforcesScope(t *testing.T) {
	e := NewEngine(&fakeConn{}, withVisitorDim(), time.Second)
	q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visits"}, Dimensions: []string{"visitor_id"}}
	if _, err := e.Run(context.Background(), Scope{OrgID: 1, SiteIDs: []uint32{1}}, q); !errors.Is(err, ErrVisitorLevel) {
		t.Fatalf("Run = %v, want ErrVisitorLevel before anything runs", err)
	}
}
