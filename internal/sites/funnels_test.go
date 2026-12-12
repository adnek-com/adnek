package sites

import (
	"errors"
	"testing"
)

func TestFunnelValidate(t *testing.T) {
	steps := func(s ...FunnelStep) []FunnelStep { return s }
	page := func(v string) FunnelStep { return FunnelStep{Type: MatchPathEquals, Value: v} }
	f := Funnel{Name: " Signup ", FunnelDefinition: FunnelDefinition{Steps: steps(
		FunnelStep{Type: MatchPathEquals, Value: " / ", Label: " Home "}, page("/pricing"),
		FunnelStep{Type: StepGoal, Value: "7"})}}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	if f.Name != "Signup" || f.Steps[0].Value != "/" || f.Steps[0].Label != "Home" || f.Mode != FunnelSameVisit {
		t.Errorf("normalised = %+v", f)
	}
	if ids := f.GoalIDs(); len(ids) != 1 || ids[0] != 7 {
		t.Errorf("GoalIDs = %v", ids)
	}
	bad := []FunnelDefinition{
		{Steps: steps(page("/a"))},
		{Steps: steps(page("/a"), page("/b"), page("/c"), page("/d"), page("/e"), page("/f"), page("/g"), page("/h"), page("/i"), page("/j"), page("/k"))},
		{Steps: steps(page("/a"), page("b"))},
		{Steps: steps(page("/a"), FunnelStep{Type: StepGoal, Value: "x"})},
		{Steps: steps(page("/a"), FunnelStep{Type: StepGoal, Value: "0"})},
		{Steps: steps(page("/a"), FunnelStep{Type: "regex", Value: "/b"})},
		{Steps: steps(page("/a"), page(" "))},
		{Steps: steps(page("/a"), page("/b")), Mode: "visitor"},
		{Steps: steps(page("/a"), page("/b")), WindowSeconds: -1},
		{Steps: steps(page("/a"), page("/b")), WindowSeconds: MaxFunnelWindow + 1},
		{Steps: steps(page("/a"), page("/b")), Mode: FunnelAcrossVisits},
	}
	for i, d := range bad {
		if err := d.Validate(); !errors.Is(err, ErrInvalidFunnel) {
			t.Errorf("%d: %+v: got %v", i, d, err)
		}
	}
	if err := (&Funnel{FunnelDefinition: FunnelDefinition{Steps: steps(page("/a"), page("/b"))}}).Validate(); !errors.Is(err, ErrInvalidFunnel) {
		t.Errorf("empty name: %v", err)
	}
	ok := FunnelDefinition{Steps: steps(page("/a"), FunnelStep{Type: MatchEventName, Value: "signup"}), Mode: FunnelAcrossVisits, WindowSeconds: 86400}
	if err := ok.Validate(); err != nil {
		t.Error(err)
	}
}
