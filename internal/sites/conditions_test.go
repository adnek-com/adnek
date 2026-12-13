package sites

import (
	"errors"
	"strings"
	"testing"
)

func TestGoalConditionsValidate(t *testing.T) {
	ok := Goal{Name: "Pro", MatchType: MatchEventName, MatchValue: "sub", ValueMode: ValueEvent,
		Conditions: []PropCondition{{Key: " plan ", Op: CondEq, Value: "pro"}}}
	if err := ok.Validate(); err != nil || ok.Conditions[0].Key != "plan" {
		t.Fatalf("valid goal: %v %+v", err, ok)
	}
	def := Goal{Name: "x", MatchType: MatchPathEquals, MatchValue: "/", Conditions: []PropCondition{}}
	if err := def.Validate(); err != nil || def.ValueMode != ValueFixed || def.Conditions != nil {
		t.Fatalf("defaults: %v %+v", err, def)
	}
	six := make([]PropCondition, 6)
	for i := range six {
		six[i] = PropCondition{Key: "k", Op: CondEq, Value: "v"}
	}
	bad := map[string]Goal{
		"conditions on a path goal": {MatchType: MatchPathEquals, MatchValue: "/", Conditions: []PropCondition{{Key: "k", Op: CondEq, Value: "v"}}},
		"six conditions":            {MatchType: MatchEventName, MatchValue: "e", Conditions: six},
		"injection key":             {MatchType: MatchEventName, MatchValue: "e", Conditions: []PropCondition{{Key: "a'] OR 1=1 --", Op: CondEq, Value: "v"}}},
		"regex op":                  {MatchType: MatchEventName, MatchValue: "e", Conditions: []PropCondition{{Key: "k", Op: "regex", Value: ".*"}}},
		"empty value":               {MatchType: MatchEventName, MatchValue: "e", Conditions: []PropCondition{{Key: "k", Op: CondEq}}},
		"long value":                {MatchType: MatchEventName, MatchValue: "e", Conditions: []PropCondition{{Key: "k", Op: CondEq, Value: strings.Repeat("v", 513)}}},
		"event value on a path":     {MatchType: MatchPathEquals, MatchValue: "/", ValueMode: ValueEvent},
		"unknown value mode":        {MatchType: MatchEventName, MatchValue: "e", ValueMode: "max"},
		"pattern without slash":     {MatchType: MatchPathMatches, MatchValue: "blog*"},
	}
	for name, g := range bad {
		g.Name = "x"
		if err := g.Validate(); !errors.Is(err, ErrInvalidGoal) {
			t.Errorf("%s: err = %v, want ErrInvalidGoal", name, err)
		}
	}
}

func TestFunnelStepConditionsValidate(t *testing.T) {
	d := FunnelDefinition{Steps: []FunnelStep{
		{Type: MatchPathMatches, Value: "/docs/*"},
		{Type: MatchEventName, Value: "done", Conditions: []PropCondition{{Key: "type", Op: CondContains, Value: "hiit"}}},
	}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	d.Steps[0].Conditions = []PropCondition{{Key: "k", Op: CondEq, Value: "v"}}
	if err := d.Validate(); !errors.Is(err, ErrInvalidFunnel) {
		t.Fatalf("conditions on a path step: %v", err)
	}
}

func TestPathPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, path string
		want          bool
	}{
		{"/blog/*/comments", "/blog/x/comments", true},
		{"/blog/*/comments", "/blog/x/y/comments", true},
		{"/blog/*/comments", "/blog/comments", false},
		{"/a.b", "/aXb", false},
		{"/50%_off", "/50%_off", true},
		{"/50%_off", "/50abcoff", false},
	} {
		if got := PathMatches(c.pattern, c.path); got != c.want {
			t.Errorf("PathMatches(%q, %q) = %v", c.pattern, c.path, got)
		}
	}
	if got := LikePattern(`/a\b%c_d*`); got != `/a\\b\%c\_d%` {
		t.Errorf("LikePattern = %s", got)
	}
}

func TestCalculatedMetricValidate(t *testing.T) {
	m := CalculatedMetric{Name: " Rate ", Op: CalcRatio, MetricA: "visits", MetricB: "visitors", Format: CalcNumber}
	if err := m.Validate(); err != nil || m.Name != "Rate" {
		t.Fatal(err)
	}
	for _, b := range []CalculatedMetric{
		{Name: "", Op: CalcRatio, MetricA: "a", MetricB: "b", Format: CalcNumber},
		{Name: "x", Op: "product", MetricA: "a", MetricB: "b", Format: CalcNumber},
		{Name: "x", Op: CalcRatio, MetricA: "a", MetricB: "b", Format: "money"},
		{Name: "x", Op: CalcRatio, MetricA: "calc:1", MetricB: "b", Format: CalcNumber},
		{Name: "x", Op: CalcRatio, MetricA: "", MetricB: "b", Format: CalcNumber},
	} {
		if err := b.Validate(); !errors.Is(err, ErrInvalidCalc) {
			t.Errorf("%+v: err = %v", b, err)
		}
	}
}
