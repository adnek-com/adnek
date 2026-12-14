package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// GoalStore reads and writes an org's goals. Writes validate the goal; errors are sites.ErrGoalNotFound,
// sites.ErrGoalExists and sites.ErrInvalidGoal.
type GoalStore interface {
	ListGoalsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Goal, error)
	GetGoal(ctx context.Context, orgID, siteID uint32, id int64) (sites.Goal, error)
	CreateGoal(ctx context.Context, orgID uint32, g sites.Goal) (sites.Goal, error)
	UpdateGoal(ctx context.Context, orgID uint32, g sites.Goal) (sites.Goal, error)
	DeleteGoal(ctx context.Context, orgID, siteID uint32, id int64) error
}

// GoalFields are the writable fields of a goal.
type GoalFields struct {
	Name       string   `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique per site."`
	MatchType  string   `json:"match_type" enum:"path_equals,path_starts_with,path_contains,path_matches,event_name,visit_duration,pages_per_visit,manual" doc:"What converts: a pageview whose path equals, starts with, contains or matches (path_matches, * = any characters) match_value; a custom event named match_value; a visit of at least match_value seconds (visit_duration) or pageviews (pages_per_visit); manual: the tracker's goal command adnek('goal', <id>, revenue?) or Matomo's trackGoal(<id>)."`
	MatchValue string   `json:"match_value,omitempty" required:"false" maxLength:"512" doc:"Path (starting with /) or event name, case-sensitive; whole seconds (1-86400) or pageviews (1-1000) for visit goals; omitted for manual goals."`
	Value      *float64 `json:"value,omitempty" minimum:"0" doc:"Revenue per conversion in the site currency; omit or 0 for none."`
	// Conditions and ValueMode apply to event_name goals only.
	Conditions []sites.PropCondition `json:"conditions,omitempty" maxItems:"5" doc:"event_name goals only: up to 5 custom property conditions (AND) the converting event must meet, e.g. plan eq pro."`
	ValueMode  string                `json:"value_mode,omitempty" enum:"fixed,event" doc:"fixed (default): value per conversion; event (event_name goals only): the value sent with the converting event, value where none was sent."`
}

// GoalPatch changes some fields of a goal; omitted fields stay as they are.
type GoalPatch struct {
	Name       *string                `json:"name,omitempty" minLength:"1" maxLength:"100"`
	MatchType  *string                `json:"match_type,omitempty" enum:"path_equals,path_starts_with,path_contains,path_matches,event_name,visit_duration,pages_per_visit,manual"`
	MatchValue *string                `json:"match_value,omitempty" maxLength:"512"`
	Value      *float64               `json:"value,omitempty" minimum:"0" doc:"Revenue per conversion; 0 removes it."`
	Archived   *bool                  `json:"archived,omitempty" doc:"Archive (true) or restore (false) the goal."`
	Conditions *[]sites.PropCondition `json:"conditions,omitempty" maxItems:"5" doc:"Replaces the property conditions; [] removes them. Changing the type away from event_name drops them (and value_mode event) unless sent."`

	ValueMode *string `json:"value_mode,omitempty" enum:"fixed,event"`
}

// GoalsOutput is the response of listGoals.
type GoalsOutput struct {
	Body struct {
		Goals []sites.Goal `json:"goals" nullable:"false"`
	}
}

// GoalOutput is the response of createGoal and updateGoal.
type GoalOutput struct {
	Body sites.Goal
}

// GoalCreateInput is the request of createGoal.
type GoalCreateInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body GoalFields
}

// GoalInput addresses one goal of a site.
type GoalInput struct {
	ID     uint32 `path:"id" doc:"The website, app or group (site id)"`
	GoalID int64  `path:"goalId" doc:"Goal id"`
}

// GoalPatchInput is the request of updateGoal.
type GoalPatchInput struct {
	GoalInput
	Body GoalPatch
}

const goalsDescription = "Goals are evaluated at query time on stored events (retroactive): a new or edited goal " +
	"applies to the whole history, also its property conditions. A visit converts a goal at most once. Query them with the metrics conversions, " +
	"conversion_rate (all active goals) and goal:<id>:conversions, goal:<id>:conversion_rate, goal:<id>:revenue."

func registerGoals(api huma.API, h *handlers) {
	o := h.o
	// site authorizes perm on one site; unknown and invisible sites are 404.
	site := func(ctx context.Context, perm authz.Permission, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, perm, id)
		if err == nil && o.Goals == nil {
			err = huma.Error503ServiceUnavailable("goals are not available")
		}
		return s.OrgID, err
	}
	written := func(ctx context.Context, orgID uint32, action string, g sites.Goal) {
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: g.SiteID, Action: action, TargetType: "goal", TargetID: itoa(g.ID),
			Details: map[string]any{"name": g.Name, "match_type": g.MatchType, "match_value": g.MatchValue, "archived": g.Archived}})
		if o.GoalsChanged != nil {
			o.GoalsChanged(orgID)
		}
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listGoals", Method: http.MethodGet, Path: "/api/v1/sites/{id}/goals",
		Summary: "List the goals of a site", Description: "Active goals first, then archived ones, each by name. " + goalsDescription,
		Tags: []string{"goals"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*GoalsOutput, error) {
		orgID, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.Goals.ListGoalsBySite(ctx, orgID, in.ID)
		if err != nil {
			return nil, goalError(ctx, err)
		}
		out := &GoalsOutput{}
		out.Body.Goals = list
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createGoal", Method: http.MethodPost, Path: "/api/v1/sites/{id}/goals", DefaultStatus: http.StatusCreated,
		Summary: "Create a goal", Description: goalsDescription, Tags: []string{"goals"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *GoalCreateInput) (*GoalOutput, error) {
		orgID, err := site(ctx, authz.GoalsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		g, err := o.Goals.CreateGoal(ctx, orgID, sites.Goal{
			SiteID: in.ID, Name: in.Body.Name, MatchType: in.Body.MatchType, MatchValue: in.Body.MatchValue, Value: in.Body.Value,
			Conditions: in.Body.Conditions, ValueMode: in.Body.ValueMode,
		})
		if err != nil {
			return nil, goalError(ctx, err)
		}
		written(ctx, orgID, "goal.created", g)
		return &GoalOutput{Body: g}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateGoal", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/goals/{goalId}",
		Summary: "Change, archive or restore a goal", Description: "Omitted fields stay as they are. " + goalsDescription,
		Tags: []string{"goals"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *GoalPatchInput) (*GoalOutput, error) {
		orgID, err := site(ctx, authz.GoalsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		g, err := o.Goals.GetGoal(ctx, orgID, in.ID, in.GoalID)
		if err != nil {
			return nil, goalError(ctx, err)
		}
		b := in.Body
		set(&g.Name, b.Name)
		set(&g.MatchType, b.MatchType)
		set(&g.MatchValue, b.MatchValue)
		set(&g.Archived, b.Archived)
		set(&g.Conditions, b.Conditions)
		set(&g.ValueMode, b.ValueMode)
		if g.MatchType != sites.MatchEventName { // event-only settings end with the type unless sent explicitly
			if b.Conditions == nil {
				g.Conditions = nil
			}
			if b.ValueMode == nil {
				g.ValueMode = sites.ValueFixed
			}
		}
		if b.Value != nil {
			g.Value = b.Value // 0 is normalised to "none" by the store
		}
		if g, err = o.Goals.UpdateGoal(ctx, orgID, g); err != nil {
			return nil, goalError(ctx, err)
		}
		written(ctx, orgID, "goal.updated", g)
		return &GoalOutput{Body: g}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteGoal", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/goals/{goalId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a goal", Description: "Prefer archiving (updateGoal) to keep the goal's reports.", Tags: []string{"goals"},
	}, string(authz.GoalsWrite), false), func(ctx context.Context, in *GoalInput) (*struct{}, error) {
		orgID, err := site(ctx, authz.GoalsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		g, err := o.Goals.GetGoal(ctx, orgID, in.ID, in.GoalID) // for the audit entry
		if err == nil {
			err = o.Goals.DeleteGoal(ctx, orgID, in.ID, in.GoalID)
		}
		if err != nil {
			return nil, goalError(ctx, err)
		}
		written(ctx, orgID, "goal.deleted", g)
		return nil, nil
	})
}

func set[T any](dst *T, v *T) {
	if v != nil {
		*dst = *v
	}
}

// goalError maps store errors to problem responses.
func goalError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrGoalNotFound):
		return huma.Error404NotFound("goal not found")
	case errors.Is(err, sites.ErrGoalExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, sites.ErrInvalidGoal):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "goal store", "err", err)
	return huma.Error500InternalServerError("goal operation failed")
}
