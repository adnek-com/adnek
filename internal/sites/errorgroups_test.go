package sites

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestErrorGroupStateValidate(t *testing.T) {
	until := time.Now()
	for _, s := range []ErrorGroupState{
		{State: ErrorOpen}, {State: ErrorResolved, ResolvedInRelease: "2026.12.13"}, {State: ErrorIgnored, IgnoredUntil: &until, IgnoreCount: 10},
		{State: ErrorIgnored, Note: strings.Repeat("ü", 500)},
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for _, s := range []ErrorGroupState{
		{State: ErrorRegressed}, {State: ""}, {State: ErrorOpen, ResolvedInRelease: "1"}, {State: ErrorResolved, IgnoreCount: 1},
		{State: ErrorOpen, IgnoredUntil: &until}, {State: ErrorResolved, ResolvedInRelease: strings.Repeat("x", 65)},
		{State: ErrorIgnored, IgnoreCount: -1}, {State: ErrorOpen, Note: strings.Repeat("x", 501)},
	} {
		if err := s.Validate(); !errors.Is(err, ErrInvalidErrorGroupState) {
			t.Errorf("%+v accepted: %v", s, err)
		}
	}
}

func TestErrorGroupStateEffective(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	before, after := t0.Add(-time.Hour), t0.Add(time.Hour)
	resolved := func(release string) ErrorGroupState {
		return ErrorGroupState{State: ErrorResolved, ResolvedInRelease: release, UpdatedAt: t0}
	}
	for name, c := range map[string]struct {
		s         ErrorGroupState
		release   string
		firstSeen time.Time // of the event's release
		want      bool
	}{
		"resolved, any release":           {resolved(""), "1.0", before, true},
		"resolved in 2.0, old 1.0 client": {resolved("2.0"), "1.0", before, false},
		"resolved in 2.0, 2.0 event":      {resolved("2.0"), "2.0", before, true},
		"resolved in 2.0, newer 2.1":      {resolved("2.0"), "2.1", after, true},
		"resolved in 2.0, no release":     {resolved("2.0"), "", before, true},
	} {
		if got := c.s.Regresses(c.release, c.firstSeen); got != c.want {
			t.Errorf("%s: regresses %v, want %v", name, got, c.want)
		}
	}
	for name, c := range map[string]struct {
		s           ErrorGroupState
		regressedAt time.Time
		want        string
	}{
		"no row":            {ErrorGroupState{}, after, ErrorOpen},
		"resolved, quiet":   {resolved(""), time.Time{}, ErrorResolved},
		"resolved, back":    {resolved("2.0"), after, ErrorRegressed},
		"resolved, earlier": {resolved(""), before, ErrorResolved},
		"ignored forever":   {ErrorGroupState{State: ErrorIgnored}, after, ErrorIgnored},
	} {
		if got := c.s.Effective(t0.Add(2*time.Hour), 5, c.regressedAt); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	until := t0.Add(time.Hour)
	ig := ErrorGroupState{State: ErrorIgnored, IgnoredUntil: &until}
	if ig.Effective(t0, 0, time.Time{}) != ErrorIgnored || ig.Effective(until, 0, time.Time{}) != ErrorOpen {
		t.Error("ignore until a time")
	}
	byCount := ErrorGroupState{State: ErrorIgnored, IgnoreCount: 10, IgnoreBase: 40}
	if byCount.Effective(t0, 49, time.Time{}) != ErrorIgnored || byCount.Effective(t0, 50, time.Time{}) != ErrorOpen {
		t.Error("ignore until n more events")
	}
}
