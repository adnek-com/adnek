package sites

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Goal match types.
const (
	MatchPathEquals     = "path_equals"
	MatchPathStartsWith = "path_starts_with"
	MatchPathContains   = "path_contains"
	MatchEventName      = "event_name"
	// Visit goals: the visit lasted at least match_value seconds / had at least match_value pageviews.
	MatchVisitDuration = "visit_duration"
	MatchPagesPerVisit = "pages_per_visit"
	// MatchManual converts on the event goal:<goal id>: Matomo's trackGoal(id) and adnek('goal', id, revenue?).
	// match_value is empty.
	MatchManual = "manual"
)

// Goal value modes: the fixed value per conversion, or the value sent with the converting event (event goals).
const (
	ValueFixed = "fixed"
	ValueEvent = "event"
)

// Visit goal thresholds.
const (
	MaxGoalDuration = 86400 // seconds
	MaxGoalPages    = 1000
)

// Goal limits (mirrored by CHECK constraints in the goals table).
const (
	MaxGoalName       = 100
	MaxGoalMatchValue = 512
	MaxGoalValue      = 1e14 // numeric(18,4)
)

var (
	// ErrGoalNotFound means the goal does not exist in the given org and site.
	ErrGoalNotFound = errors.New("goal not found")
	// ErrGoalExists means the site already has a goal with that name.
	ErrGoalExists = errors.New("a goal with this name already exists")
	// ErrInvalidGoal wraps every Goal.Validate error.
	ErrInvalidGoal = errors.New("invalid goal")
)

// Goal is a conversion definition of a site. Goals are evaluated at query time on raw events
// (retroactive): a new or edited goal applies to all stored history.
type Goal struct {
	ID         int64  `json:"id"`
	OrgID      uint32 `json:"-"`
	SiteID     uint32 `json:"site_id"`
	Name       string `json:"name" doc:"Display name, unique per site (1-100 characters)."`
	MatchType  string `json:"match_type" enum:"path_equals,path_starts_with,path_contains,path_matches,event_name,visit_duration,pages_per_visit,manual" doc:"What converts: a pageview whose path equals, starts with, contains or matches (path_matches, * = any characters) match_value; a custom event named match_value; a visit of at least match_value seconds (visit_duration) or pageviews (pages_per_visit); manual: the tracker's goal command (event goal:<id>, revenue from the command)."`
	MatchValue string `json:"match_value" doc:"Path (starting with /) or event name, case-sensitive (1-512 characters); whole seconds (1-86400) or pageviews (1-1000); empty for manual goals."`
	// Conditions narrow an event_name goal to events whose custom properties match (AND).
	Conditions []PropCondition `json:"conditions,omitempty" maxItems:"5" doc:"event_name goals only: up to 5 custom property conditions, all must match on the converting event."`
	Value      *float64        `json:"value" doc:"Revenue per conversion in the site currency; null = no revenue."`
	// ValueMode event takes the revenue from the converting event's value (highest per visit), Value where it sent none.
	ValueMode string    `json:"value_mode" enum:"fixed,event" doc:"fixed: value per conversion; event (event_name goals only): the value sent with the converting event (the highest in the visit), value where none was sent."`
	Archived  bool      `json:"archived" doc:"Archived goals are hidden from reports and excluded from conversions; their per-goal metrics stay queryable."`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Validate trims Name and MatchValue in place, normalises a zero Value to nil and checks all fields;
// errors wrap ErrInvalidGoal.
func (g *Goal) Validate() error {
	g.Name = strings.TrimSpace(g.Name)
	g.MatchValue = strings.TrimSpace(g.MatchValue)
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidGoal, fmt.Sprintf(format, a...))
	}
	switch {
	case g.Name == "" || utf8.RuneCountInString(g.Name) > MaxGoalName:
		return bad("name must be 1-%d characters", MaxGoalName)
	case g.MatchType == MatchManual:
		g.MatchValue = "" // the goal's own id decides (event goal:<id>)
	case g.MatchValue == "" || utf8.RuneCountInString(g.MatchValue) > MaxGoalMatchValue:
		return bad("match_value must be 1-%d characters", MaxGoalMatchValue)
	}
	switch g.MatchType {
	case MatchPathEquals, MatchPathStartsWith, MatchPathContains, MatchPathMatches:
		if !strings.HasPrefix(g.MatchValue, "/") {
			return bad("a path match_value must start with /")
		}
	case MatchEventName, MatchManual:
	case MatchVisitDuration, MatchPagesPerVisit:
		limit := MaxGoalDuration
		if g.MatchType == MatchPagesPerVisit {
			limit = MaxGoalPages
		}
		n, err := strconv.Atoi(g.MatchValue)
		if err != nil || n < 1 || n > limit {
			return bad("match_value must be a whole number from 1 to %d", limit)
		}
		g.MatchValue = strconv.Itoa(n) // one spelling: "007" -> "7"
	default:
		return bad("match_type must be path_equals, path_starts_with, path_contains, path_matches, event_name, visit_duration, pages_per_visit or manual")
	}
	if len(g.Conditions) > 0 && g.MatchType != MatchEventName {
		return bad("property conditions need match_type event_name")
	}
	if err := validateConditions(g.Conditions); err != nil {
		return bad("%s", err)
	}
	if len(g.Conditions) == 0 {
		g.Conditions = nil // one representation of "none"
	}
	switch g.ValueMode {
	case "":
		g.ValueMode = ValueFixed
	case ValueFixed:
	case ValueEvent:
		if g.MatchType != MatchEventName {
			return bad("value_mode event needs match_type event_name")
		}
	default:
		return bad("value_mode must be fixed or event")
	}
	if g.Value != nil && (math.IsNaN(*g.Value) || *g.Value < 0 || *g.Value >= MaxGoalValue) {
		return bad("value must be between 0 and 99999999999999.9999")
	}
	if g.Value != nil && *g.Value == 0 {
		g.Value = nil // 0 and null both mean "no revenue"; one representation
	}
	return nil
}
