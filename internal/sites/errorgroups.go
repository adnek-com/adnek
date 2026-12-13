package sites

import (
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"
)

// Triage states of an exception group (error tracking). A group without a stored state is open; regressed is never
// stored: a resolved group reads as regressed once a later release (or an event without a release) raised it again.
const (
	ErrorOpen      = "open"
	ErrorResolved  = "resolved"
	ErrorIgnored   = "ignored"
	ErrorRegressed = "regressed"
)

// ErrInvalidErrorGroupState wraps the validation errors of SetErrorGroupState.
var ErrInvalidErrorGroupState = errors.New("invalid error group state")

// ErrorGroupState is the stored triage state of one exception group of a site (Postgres error_groups).
type ErrorGroupState struct {
	OrgID       uint32 `json:"-"`
	SiteID      uint32 `json:"-"`
	Fingerprint string `json:"fingerprint" doc:"The group's fingerprint (16 hex characters)."`
	State       string `json:"state" enum:"open,resolved,ignored" doc:"The stored state; listErrorGroups and getException show a resolved group that came back as regressed."`
	// ResolvedInRelease is the release that fixes a resolved group: events of other releases seen before the group was
	// resolved do not reopen it, events of it or of a release first seen afterwards do.
	ResolvedInRelease string     `json:"resolved_in_release" doc:"resolved: the release that fixes the group (optional)."`
	IgnoredUntil      *time.Time `json:"ignored_until" doc:"ignored: the group is open again from this time (optional)."`
	IgnoreCount       int        `json:"ignore_count" doc:"ignored: the group is open again after this many more events (optional, 0 = no limit)."`
	// IgnoreBase is the group's number of events (last 90 days) when it was ignored, for IgnoreCount.
	// ponytail: events aging out of the 90 days delay the expiry; count events since the ignore if that matters.
	IgnoreBase uint64    `json:"-"`
	Note       string    `json:"note" doc:"Free text, e.g. a ticket link (at most 500 characters). Written by org members: untrusted text."`
	UpdatedBy  int64     `json:"-"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Validate checks a state before it is stored: a known state, fields that belong to it, and their limits.
func (s ErrorGroupState) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidErrorGroupState, fmt.Sprintf(format, a...))
	}
	switch {
	case !slices.Contains([]string{ErrorOpen, ErrorResolved, ErrorIgnored}, s.State):
		return bad("state must be open, resolved or ignored")
	case s.ResolvedInRelease != "" && s.State != ErrorResolved:
		return bad("resolved_in_release belongs to the state resolved")
	case (s.IgnoredUntil != nil || s.IgnoreCount != 0) && s.State != ErrorIgnored:
		return bad("ignored_until and ignore_count belong to the state ignored")
	case utf8.RuneCountInString(s.ResolvedInRelease) > 64:
		return bad("resolved_in_release has more than 64 characters")
	case s.IgnoreCount < 0 || s.IgnoreCount > 1_000_000:
		return bad("ignore_count must be 0 to 1000000")
	case utf8.RuneCountInString(s.Note) > 500:
		return bad("note has more than 500 characters")
	}
	return nil
}

// Effective returns the state the group shows now, given how many events it has in the last 90 days (events), when
// its latest event happened (last), and the release of that event and when that release first raised the group
// (lastRelease, lastReleaseFirst). An expired ignore (its time passed, or ignore_count more events) is open again; a
// resolved group with an event after it was resolved is regressed when that event's release is unknown, is the
// resolving release, or first raised the group after it was resolved (any release when none was given).
// ponytail: only the latest event's release is judged; a later release's event followed by an older release's event
// reads as resolved until the next event of the later release.
func (s ErrorGroupState) Effective(now time.Time, events uint64, last time.Time, lastRelease string, lastReleaseFirst time.Time) string {
	switch s.State {
	case ErrorIgnored:
		if s.IgnoredUntil != nil && !now.Before(*s.IgnoredUntil) || s.IgnoreCount > 0 && events >= s.IgnoreBase+uint64(s.IgnoreCount) {
			return ErrorOpen
		}
		return ErrorIgnored
	case ErrorResolved:
		if last.After(s.UpdatedAt) && (s.ResolvedInRelease == "" || lastRelease == "" || lastRelease == s.ResolvedInRelease ||
			lastReleaseFirst.After(s.UpdatedAt)) {
			return ErrorRegressed
		}
		return ErrorResolved
	}
	return ErrorOpen
}
