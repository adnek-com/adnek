package sites

import (
	"errors"
	"strings"
	"testing"
)

func TestGoalValidate(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	ok := []Goal{
		{Name: " Signup ", MatchType: MatchPathEquals, MatchValue: " /signup "},
		{Name: "Docs", MatchType: MatchPathStartsWith, MatchValue: "/docs", Value: f(1.5)},
		{Name: "Checkout", MatchType: MatchPathContains, MatchValue: "/checkout"},
		{Name: strings.Repeat("ä", MaxGoalName), MatchType: MatchEventName, MatchValue: "signup"},
		{Name: "Engaged", MatchType: MatchVisitDuration, MatchValue: "86400"},
		{Name: "Deep", MatchType: MatchPagesPerVisit, MatchValue: "1"},
	}
	for _, g := range ok {
		if err := g.Validate(); err != nil {
			t.Errorf("%+v: %v", g, err)
		}
	}
	g := Goal{Name: " Signup ", MatchType: MatchPathEquals, MatchValue: " /signup ", Value: f(0)}
	if err := g.Validate(); err != nil || g.Name != "Signup" || g.MatchValue != "/signup" || g.Value != nil {
		t.Errorf("normalised = %+v, %v", g, err)
	}
	m := Goal{Name: "Lead", MatchType: MatchManual, MatchValue: "ignored"}
	p := Goal{Name: "Pages", MatchType: MatchPagesPerVisit, MatchValue: " 007 "}
	if err1, err2 := m.Validate(), p.Validate(); err1 != nil || err2 != nil || m.MatchValue != "" || p.MatchValue != "7" {
		t.Errorf("manual / pages = %+v %+v, %v %v", m, p, err1, err2)
	}
	bad := []Goal{
		{Name: "", MatchType: MatchPathEquals, MatchValue: "/a"},
		{Name: strings.Repeat("a", MaxGoalName+1), MatchType: MatchPathEquals, MatchValue: "/a"},
		{Name: "a", MatchType: MatchPathEquals, MatchValue: "signup"},
		{Name: "a", MatchType: MatchPathContains, MatchValue: "checkout"},
		{Name: "a", MatchType: MatchEventName, MatchValue: ""},
		{Name: "a", MatchType: MatchEventName, MatchValue: strings.Repeat("a", MaxGoalMatchValue+1)},
		{Name: "a", MatchType: "regex", MatchValue: "/a"},
		{Name: "a", MatchType: MatchEventName, MatchValue: "x", Value: f(-1)},
		{Name: "a", MatchType: MatchEventName, MatchValue: "x", Value: f(MaxGoalValue)},
		{Name: "a", MatchType: MatchVisitDuration, MatchValue: "0"},
		{Name: "a", MatchType: MatchVisitDuration, MatchValue: "86401"},
		{Name: "a", MatchType: MatchPagesPerVisit, MatchValue: "2.5"},
		{Name: "a", MatchType: MatchPagesPerVisit, MatchValue: "1001"},
	}
	for _, g := range bad {
		if err := g.Validate(); !errors.Is(err, ErrInvalidGoal) {
			t.Errorf("%+v: err = %v, want ErrInvalidGoal", g, err)
		}
	}
}
