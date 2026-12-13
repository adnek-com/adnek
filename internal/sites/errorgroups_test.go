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
		last      time.Time
		release   string
		firstSeen time.Time // of the latest event's release
		want      string
	}{
		"no row":                          {ErrorGroupState{}, after, "", before, ErrorOpen},
		"resolved, quiet":                 {resolved(""), before, "1.0", before, ErrorResolved},
		"resolved, any event":             {resolved(""), after, "1.0", before, ErrorRegressed},
		"resolved in 2.0, old 1.0 client": {resolved("2.0"), after, "1.0", before, ErrorResolved},
		"resolved in 2.0, 2.0 event":      {resolved("2.0"), after, "2.0", after, ErrorRegressed},
		"resolved in 2.0, newer 2.1":      {resolved("2.0"), after, "2.1", after, ErrorRegressed},
		"resolved in 2.0, no release":     {resolved("2.0"), after, "", before, ErrorRegressed},
		"ignored forever":                 {ErrorGroupState{State: ErrorIgnored}, after, "", before, ErrorIgnored},
	} {
		if got := c.s.Effective(t0.Add(2*time.Hour), 5, c.last, c.release, c.firstSeen); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	until := t0.Add(time.Hour)
	ig := ErrorGroupState{State: ErrorIgnored, IgnoredUntil: &until}
	if ig.Effective(t0, 0, t0, "", t0) != ErrorIgnored || ig.Effective(until, 0, t0, "", t0) != ErrorOpen {
		t.Error("ignore until a time")
	}
	byCount := ErrorGroupState{State: ErrorIgnored, IgnoreCount: 10, IgnoreBase: 40}
	if byCount.Effective(t0, 49, t0, "", t0) != ErrorIgnored || byCount.Effective(t0, 50, t0, "", t0) != ErrorOpen {
		t.Error("ignore until n more events")
	}
}
