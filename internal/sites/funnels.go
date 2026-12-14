package sites

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// StepGoal is the funnel step type that references a goal; the other step types are the goal match types.
const StepGoal = "goal_id"

// Funnel modes.
const (
	FunnelSameVisit    = "same_visit"
	FunnelAcrossVisits = "across_visits"
)

// Funnel limits (name and steps mirrored by CHECK constraints in the funnels table).
const (
	MinFunnelSteps   = 2
	MaxFunnelSteps   = 10
	MaxFunnelName    = 100
	MaxStepLabel     = 100
	MaxFunnelWindow  = 30 * 24 * 3600 // seconds
	MinFunnelWindow  = 60
	maxStepValueSize = MaxGoalMatchValue
)

var (
	// ErrFunnelNotFound means the funnel does not exist in the given org and site.
	ErrFunnelNotFound = errors.New("funnel not found")
	// ErrFunnelExists means the site already has a funnel with that name.
	ErrFunnelExists = errors.New("a funnel with this name already exists")
	// ErrInvalidFunnel wraps every validation error of a funnel.
	ErrInvalidFunnel = errors.New("invalid funnel")
)

// FunnelStep is one ordered step of a funnel.
type FunnelStep struct {
	Type  string `json:"type" enum:"path_equals,path_starts_with,path_contains,path_matches,event_name,goal_id" doc:"A pageview whose path equals, starts with, contains or matches (path_matches, * = any characters) value, a custom event named value, or an action that converts the goal with id value." jsonschema:"path_equals, path_starts_with, path_contains, path_matches (value = path starting with /; path_matches: * = any characters), event_name (value = custom event name) or goal_id (value = goal id from list_goals)."`
	Value string `json:"value" minLength:"1" maxLength:"512" doc:"Path (starting with /), event name or goal id; case-sensitive." jsonschema:"Path (starting with /), event name or goal id; case-sensitive."`
	Label string `json:"label,omitempty" maxLength:"100" doc:"Optional display name of the step." jsonschema:"Optional display name of the step."`
	// SiteID restricts the step to one member of a group (0: any member, or the funnel's own website or app).
	SiteID uint32 `json:"site_id,omitempty" doc:"Funnels of a group only: the member website or app (site id) the step happens on; omitted = any member. A goal step's goal must belong to that member." jsonschema:"Funnels of a group only: the member site id the step happens on (from list_sites site_ids); omitted = any member."`
	// Conditions narrow an event_name step to events whose custom properties match (AND).
	Conditions []PropCondition `json:"conditions,omitempty" maxItems:"5" doc:"event_name steps only: up to 5 custom property conditions, all must match on the step's event." jsonschema:"event_name steps only: up to 5 custom property conditions {key, op (eq, neq, contains, starts_with), value}, all must match."`
}

// FunnelDefinition is what a funnel counts; it is evaluated at query time on stored events (retroactive).
type FunnelDefinition struct {
	Steps         []FunnelStep `json:"steps" minItems:"2" maxItems:"10" nullable:"false" doc:"2-10 ordered steps." jsonschema:"2-10 ordered steps."`
	WindowSeconds int          `json:"window_seconds" required:"false" minimum:"0" maximum:"2592000" doc:"Max seconds from the first to the last step; 0 = no limit (the whole visit). across_visits needs 60-2592000 (30 days)." jsonschema:"Max seconds from the first to the last step; 0 = no limit (whole visit). across_visits needs 60-2592000 (30 days)."`
	Mode          string       `json:"mode,omitempty" enum:"same_visit,across_visits" doc:"same_visit (default): one visit is one try, counts are visits. across_visits: the visits of one visitor within the window, counts are visitors (cookieless visitor ids rotate at midnight in the time zone of the website or app, so this links visits of one local day unless the visitor consented)." jsonschema:"same_visit (default; counts visits) or across_visits (counts visitors; cookieless visitor ids rotate daily)."`
	StrictOrder   bool         `json:"strict_order" required:"false" doc:"Each step must be the next pageview after the previous step (custom events that are no step are ignored). Default false." jsonschema:"true: each step must be the next pageview after the previous one."`
}

// Funnel is a saved funnel of a site.
type Funnel struct {
	ID     int64  `json:"id"`
	OrgID  uint32 `json:"-"`
	SiteID uint32 `json:"site_id"`
	Name   string `json:"name" doc:"Display name, unique per site (1-100 characters)."`
	FunnelDefinition
	Archived  bool      `json:"archived" doc:"Archived funnels are hidden from the funnel list; they can still be run."`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// GoalIDs returns the goal ids the definition's goal_id steps refer to (valid after Validate).
func (d FunnelDefinition) GoalIDs() []int64 {
	var out []int64
	for _, s := range d.Steps {
		if s.Type == StepGoal {
			id, _ := strconv.ParseInt(s.Value, 10, 64)
			out = append(out, id)
		}
	}
	return out
}

// Validate trims step values and labels in place, defaults Mode to same_visit and checks all fields;
// errors wrap ErrInvalidFunnel.
func (d *FunnelDefinition) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidFunnel, fmt.Sprintf(format, a...))
	}
	if len(d.Steps) < MinFunnelSteps || len(d.Steps) > MaxFunnelSteps {
		return bad("a funnel needs %d-%d steps", MinFunnelSteps, MaxFunnelSteps)
	}
	for i := range d.Steps {
		s := &d.Steps[i]
		s.Value, s.Label = strings.TrimSpace(s.Value), strings.TrimSpace(s.Label)
		n := i + 1
		if s.Value == "" || utf8.RuneCountInString(s.Value) > maxStepValueSize {
			return bad("step %d: value must be 1-%d characters", n, maxStepValueSize)
		}
		if utf8.RuneCountInString(s.Label) > MaxStepLabel {
			return bad("step %d: label must be at most %d characters", n, MaxStepLabel)
		}
		switch s.Type {
		case MatchPathEquals, MatchPathStartsWith, MatchPathContains, MatchPathMatches:
			if !strings.HasPrefix(s.Value, "/") {
				return bad("step %d: a path must start with /", n)
			}
		case MatchEventName:
		case StepGoal:
			if id, err := strconv.ParseInt(s.Value, 10, 64); err != nil || id <= 0 {
				return bad("step %d: value must be a goal id", n)
			}
		default:
			return bad("step %d: type must be path_equals, path_starts_with, path_contains, path_matches, event_name or goal_id", n)
		}
		if len(s.Conditions) > 0 && s.Type != MatchEventName {
			return bad("step %d: property conditions need type event_name", n)
		}
		if err := validateConditions(s.Conditions); err != nil {
			return bad("step %d: %s", n, err)
		}
		if len(s.Conditions) == 0 {
			s.Conditions = nil
		}
	}
	switch d.Mode {
	case "":
		d.Mode = FunnelSameVisit
	case FunnelSameVisit, FunnelAcrossVisits:
	default:
		return bad("mode must be same_visit or across_visits")
	}
	switch {
	case d.WindowSeconds < 0 || d.WindowSeconds > MaxFunnelWindow:
		return bad("window_seconds must be 0-%d", MaxFunnelWindow)
	case d.Mode == FunnelAcrossVisits && d.WindowSeconds < MinFunnelWindow:
		return bad("across_visits needs a window of %d-%d seconds", MinFunnelWindow, MaxFunnelWindow)
	}
	if d.Mode != FunnelAcrossVisits && len(d.StepSites()) > 1 {
		return bad("steps on different websites or apps need mode across_visits (a visit never spans two of them)")
	}
	return nil
}

// StepSites returns the distinct site ids the steps name (Funnels of a group), in step order.
func (d FunnelDefinition) StepSites() []uint32 {
	var out []uint32
	for _, s := range d.Steps {
		if s.SiteID != 0 && !slices.Contains(out, s.SiteID) {
			out = append(out, s.SiteID)
		}
	}
	return out
}

// Validate trims the name and validates the definition; errors wrap ErrInvalidFunnel.
func (f *Funnel) Validate() error {
	f.Name = strings.TrimSpace(f.Name)
	if f.Name == "" || utf8.RuneCountInString(f.Name) > MaxFunnelName {
		return fmt.Errorf("%w: name must be 1-%d characters", ErrInvalidFunnel, MaxFunnelName)
	}
	return f.FunnelDefinition.Validate()
}
