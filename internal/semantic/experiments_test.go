package semantic

import (
	"math"
	"testing"
)

func TestTwoProportionZTest(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-3 }
	// 100/1000 vs 130/1000: pooled 0.115, se = sqrt(0.115*0.885*0.002) = 0.014267, z = 0.03/0.014267 = 2.1027.
	z, p, ok := TwoProportionZTest(100, 1000, 130, 1000)
	if !ok || !near(z, 2.1027) || !near(p, 0.0355) {
		t.Fatalf("z = %v, p = %v, ok = %v; want 2.1027, 0.0355", z, p, ok)
	}
	// Symmetric: the lower variant gives -z and the same p.
	z2, p2, _ := TwoProportionZTest(130, 1000, 100, 1000)
	if !near(z2, -z) || !near(p2, p) {
		t.Fatalf("swapped: z = %v, p = %v", z2, p2)
	}
	// Equal rates: z 0, p 1.
	if z, p, ok := TwoProportionZTest(50, 500, 50, 500); !ok || z != 0 || !near(p, 1) {
		t.Fatalf("equal: z = %v, p = %v", z, p)
	}
	// Undefined: an empty group, no conversions at all, everyone converted, more conversions than visits.
	for _, c := range [][4]uint64{{0, 0, 5, 10}, {0, 100, 0, 100}, {100, 100, 50, 50}, {11, 10, 1, 10}} {
		if _, _, ok := TwoProportionZTest(c[0], c[1], c[2], c[3]); ok {
			t.Fatalf("%v: want undefined", c)
		}
	}
}

func TestAssembleExperiment(t *testing.T) {
	ex := assembleExperiment("exp_checkout", []ExperimentVariant{
		{Variant: "b", Visits: 1000, Conversions: 130},
		{Variant: "control", Visits: 1000, Conversions: 100},
		{Variant: "a", Visits: 1000, Conversions: 104},
		{Variant: "tiny", Visits: 40, Conversions: 9},
	})
	if ex.Name != "checkout" || ex.Property != "exp_checkout" || ex.Visits != 3040 {
		t.Fatalf("experiment = %+v", ex)
	}
	got := map[string]ExperimentVariant{}
	order := []string{}
	for _, v := range ex.Variants {
		got[v.Variant], order = v, append(order, v.Variant)
	}
	if order[0] != "control" || order[1] != "a" || order[2] != "b" || order[3] != "tiny" {
		t.Fatalf("order = %v, want control first, then by name", order)
	}
	if c := got["control"]; !c.Control || c.Status != VariantControl || c.Uplift != nil || c.PValue != nil || c.ConversionRate != 0.1 {
		t.Fatalf("control = %+v", c)
	}
	if b := got["b"]; b.Status != VariantSignificant || b.Uplift == nil || *b.Uplift != 0.3 || b.PValue == nil || *b.PValue != 0.0355 {
		t.Fatalf("b = %+v", b)
	}
	if a := got["a"]; a.Status != VariantNotSignificant || a.PValue == nil || *a.PValue < 0.05 {
		t.Fatalf("a = %+v", a)
	}
	// Below the minimum sample: uplift shown, no test.
	if tiny := got["tiny"]; tiny.Status != VariantInsufficient || tiny.PValue != nil || tiny.Uplift == nil {
		t.Fatalf("tiny = %+v", tiny)
	}

	// Without a variant named control, the first by name is the baseline; a control without conversions has no uplift
	// and too few conversions for a test.
	ex = assembleExperiment("exp_x", []ExperimentVariant{{Variant: "y", Visits: 500, Conversions: 20}, {Variant: "x", Visits: 500}})
	if ex.Variants[0].Variant != "x" || !ex.Variants[0].Control {
		t.Fatalf("baseline = %+v", ex.Variants[0])
	}
	if y := ex.Variants[1]; y.Uplift != nil || y.Status != VariantInsufficient {
		t.Fatalf("y = %+v", y)
	}
}
