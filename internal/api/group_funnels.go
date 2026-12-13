package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Saved cross-site funnels of a site group (Postgres 00045): steps on the group's member sites, counting people.

// GroupFunnelStore keeps the saved funnels of site groups. Errors: sites.ErrFunnelNotFound, sites.ErrFunnelExists,
// sites.ErrInvalidFunnel.
type GroupFunnelStore interface {
	ListGroupFunnels(ctx context.Context, orgID, groupID uint32) ([]sites.GroupFunnel, error)
	GetGroupFunnel(ctx context.Context, orgID, groupID uint32, id int64) (sites.GroupFunnel, error)
	CreateGroupFunnel(ctx context.Context, f sites.GroupFunnel) (sites.GroupFunnel, error)
	UpdateGroupFunnel(ctx context.Context, f sites.GroupFunnel) (sites.GroupFunnel, error)
	DeleteGroupFunnel(ctx context.Context, orgID, groupID uint32, id int64) error
}

// GroupFunnelFields are the fields of a new cross-site funnel.
type GroupFunnelFields struct {
	Name       string                  `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique per group."`
	Steps      []sites.GroupFunnelStep `json:"steps" minItems:"2" maxItems:"10" nullable:"false" doc:"2-10 ordered steps, each on a member site."`
	WindowDays int                     `json:"window_days,omitempty" minimum:"0" maximum:"30" doc:"All steps must happen within this many days of the first; default 7, 1-30."`
}

// GroupFunnelPatch changes some fields of a cross-site funnel; omitted fields stay.
type GroupFunnelPatch struct {
	Name       *string                  `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Steps      *[]sites.GroupFunnelStep `json:"steps,omitempty" minItems:"2" maxItems:"10" doc:"Replaces all steps."`
	WindowDays *int                     `json:"window_days,omitempty" minimum:"1" maximum:"30"`
}

// GroupFunnelRef addresses one saved funnel of a site group.
type GroupFunnelRef struct {
	SiteGroupInput
	FunnelID int64 `path:"funnelId" doc:"Funnel id"`
}

// GroupFunnelCreateInput is the request of createGroupFunnel.
type GroupFunnelCreateInput struct {
	SiteGroupInput
	Body GroupFunnelFields
}

// GroupFunnelPatchInput is the request of updateGroupFunnel.
type GroupFunnelPatchInput struct {
	GroupFunnelRef
	Body GroupFunnelPatch
}

// GroupFunnelRunBody is the period of a saved cross-site funnel's run.
type GroupFunnelRunBody struct {
	From     string                 `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To       string                 `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone string                 `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC."`
	Compare  *semantic.FunnelPeriod `json:"compare,omitempty" doc:"Optional comparison period (max 92 days); its steps are returned in previous."`
}

// GroupFunnelRunInput is the request of runGroupFunnel.
type GroupFunnelRunInput struct {
	GroupFunnelRef
	Body GroupFunnelRunBody
}

// GroupFunnelBatchBody is the request body of runGroupFunnels.
type GroupFunnelBatchBody struct {
	From     string  `json:"from" doc:"First day, YYYY-MM-DD, inclusive."`
	To       string  `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 92 days."`
	Timezone string  `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default UTC."`
	IDs      []int64 `json:"ids,omitempty" maxItems:"50" doc:"Funnels to run, in this order (max 50); default the group's first 50 by name. Unknown ids are left out."`
}

// GroupFunnelBatchInput is the request of runGroupFunnels.
type GroupFunnelBatchInput struct {
	SiteGroupInput
	Body GroupFunnelBatchBody
}

// GroupFunnelHeadlineRow is one funnel of a batch run.
type GroupFunnelHeadlineRow struct {
	ID int64 `json:"id"`
	semantic.GroupFunnelHeadline
}

// GroupFunnelBatchOutput is the response of runGroupFunnels.
type GroupFunnelBatchOutput struct {
	Body struct {
		Funnels []GroupFunnelHeadlineRow `json:"funnels" nullable:"false"`
	}
}

// GroupFunnelsOutput is the response of listGroupFunnels.
type GroupFunnelsOutput struct {
	Body struct {
		Funnels []sites.GroupFunnel `json:"funnels" nullable:"false"`
	}
}

// SavedGroupFunnelOutput is the response of getGroupFunnel, createGroupFunnel and updateGroupFunnel.
type SavedGroupFunnelOutput struct{ Body sites.GroupFunnel }

const groupFunnelsDescription = "Cross-site funnels count people (visitor ids joined across the group's sites, see site groups) who did " +
	"the steps in order within window_days. Each step names a member site and optionally a path prefix or a goal of that site. " +
	"They are evaluated on stored events at query time; periods cover at most 92 days."

func registerGroupFunnels(api huma.API, h *handlers) {
	o := h.o
	// scope authorizes perm on every member of the group (groupScope) and needs the store.
	scope := func(ctx context.Context, id uint32, perm authz.Permission) (sites.Group, error) {
		g, err := h.groupScope(ctx, id, perm)
		if err == nil && o.GroupFunnels == nil {
			err = huma.Error503ServiceUnavailable("cross-site funnels are not available")
		}
		return g, err
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listGroupFunnels", Method: http.MethodGet, Path: "/api/v1/site-groups/{groupId}/funnels",
		Summary: "List the cross-site funnels of a site group", Description: "By name. Needs stats:read on every member (else 403). " + groupFunnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteGroupInput) (*GroupFunnelsOutput, error) {
		g, err := scope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		list, err := o.GroupFunnels.ListGroupFunnels(ctx, g.OrgID, g.ID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		out := &GroupFunnelsOutput{}
		out.Body.Funnels = list
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getGroupFunnel", Method: http.MethodGet, Path: "/api/v1/site-groups/{groupId}/funnels/{funnelId}",
		Summary: "Get a cross-site funnel", Description: "Needs stats:read on every member (else 403). " + groupFunnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *GroupFunnelRef) (*SavedGroupFunnelOutput, error) {
		g, err := scope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		f, err := o.GroupFunnels.GetGroupFunnel(ctx, g.OrgID, g.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		return &SavedGroupFunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createGroupFunnel", Method: http.MethodPost, Path: "/api/v1/site-groups/{groupId}/funnels", DefaultStatus: http.StatusCreated,
		Summary: "Create a cross-site funnel", Description: "Needs funnels:write on every member (else 403); 409 when the name is taken in the group. " + groupFunnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *GroupFunnelCreateInput) (*SavedGroupFunnelOutput, error) {
		g, err := scope(ctx, in.ID, authz.FunnelsWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		f := sites.GroupFunnel{OrgID: g.OrgID, GroupID: g.ID, Name: strings.TrimSpace(b.Name), Steps: b.Steps,
			WindowDays: cmp.Or(b.WindowDays, sites.DefaultGroupFunnelWin)}
		if err := h.checkGroupFunnel(ctx, g, f); err != nil {
			return nil, err
		}
		if f, err = o.GroupFunnels.CreateGroupFunnel(ctx, f); err != nil {
			return nil, funnelError(ctx, err)
		}
		return &SavedGroupFunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateGroupFunnel", Method: http.MethodPatch, Path: "/api/v1/site-groups/{groupId}/funnels/{funnelId}",
		Summary: "Change a cross-site funnel", Description: "Omitted fields stay. Needs funnels:write on every member (else 403). " + groupFunnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *GroupFunnelPatchInput) (*SavedGroupFunnelOutput, error) {
		g, err := scope(ctx, in.ID, authz.FunnelsWrite)
		if err != nil {
			return nil, err
		}
		f, err := o.GroupFunnels.GetGroupFunnel(ctx, g.OrgID, g.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		b := in.Body
		set(&f.Name, b.Name)
		set(&f.Steps, b.Steps)
		set(&f.WindowDays, b.WindowDays)
		f.Name = strings.TrimSpace(f.Name)
		if b.Steps != nil || b.WindowDays != nil {
			if err := h.checkGroupFunnel(ctx, g, f); err != nil {
				return nil, err
			}
		}
		if f, err = o.GroupFunnels.UpdateGroupFunnel(ctx, f); err != nil {
			return nil, funnelError(ctx, err)
		}
		return &SavedGroupFunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteGroupFunnel", Method: http.MethodDelete, Path: "/api/v1/site-groups/{groupId}/funnels/{funnelId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a cross-site funnel", Description: "Funnels store no data, so nothing else is lost. Needs funnels:write on every member (else 403).",
		Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *GroupFunnelRef) (*struct{}, error) {
		g, err := scope(ctx, in.ID, authz.FunnelsWrite)
		if err != nil {
			return nil, err
		}
		if err := o.GroupFunnels.DeleteGroupFunnel(ctx, g.OrgID, g.ID, in.FunnelID); err != nil {
			return nil, funnelError(ctx, err)
		}
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runGroupFunnel", Method: http.MethodPost, Path: "/api/v1/site-groups/{groupId}/funnels/{funnelId}/run",
		Summary: "Run a cross-site funnel",
		Description: "People per step, in order (not a rate: compute shares from people), optionally for a comparison period " +
			"(previous). A step whose site left the group or whose goal was deleted answers 400. Needs stats:read on every member (else 403). " +
			groupFunnelsDescription,
		Tags: []string{"query", "funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *GroupFunnelRunInput) (*GroupFunnelOutput, error) {
		g, err := scope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		if o.GroupFunnel == nil {
			return nil, huma.Error503ServiceUnavailable("funnels are not available")
		}
		f, err := o.GroupFunnels.GetGroupFunnel(ctx, g.OrgID, g.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		b := in.Body
		res, err := o.GroupFunnel(ctx, g.OrgID, g.SiteIDs, semantic.GroupFunnelQuery{From: b.From, To: b.To, Timezone: b.Timezone,
			WindowDays: f.WindowDays, Steps: f.Steps, Compare: b.Compare})
		if err != nil {
			return nil, queryError(ctx, err)
		}
		return &GroupFunnelOutput{Body: res}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runGroupFunnels", Method: http.MethodPost, Path: "/api/v1/site-groups/{groupId}/funnels/run",
		Summary: "Run several cross-site funnels (headlines)",
		Description: "Entered, completed and conversion of up to 50 saved funnels of a group (the funnel list). Each headline equals " +
			"runGroupFunnel's first and last step; a funnel that cannot be computed (e.g. a step's site left the group) has an error " +
			"instead. Needs stats:read on every member (else 403). " + groupFunnelsDescription,
		Tags: []string{"query", "funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *GroupFunnelBatchInput) (*GroupFunnelBatchOutput, error) {
		g, err := scope(ctx, in.ID, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		if o.GroupFunnelBatch == nil {
			return nil, huma.Error503ServiceUnavailable("funnels are not available")
		}
		all, err := o.GroupFunnels.ListGroupFunnels(ctx, g.OrgID, g.ID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		b := in.Body
		list := all
		if len(b.IDs) > 0 {
			list = nil
			for _, id := range b.IDs {
				if i := slices.IndexFunc(all, func(f sites.GroupFunnel) bool { return f.ID == id }); i >= 0 {
					list = append(list, all[i])
				}
			}
		}
		list = list[:min(len(list), semantic.FunnelBatchMax)]
		qs := make([]semantic.GroupFunnelQuery, len(list))
		for i, f := range list {
			qs[i] = semantic.GroupFunnelQuery{From: b.From, To: b.To, Timezone: b.Timezone, WindowDays: f.WindowDays, Steps: f.Steps}
		}
		heads, err := o.GroupFunnelBatch(ctx, g.OrgID, g.SiteIDs, qs)
		if err != nil {
			return nil, queryError(ctx, err)
		}
		out := &GroupFunnelBatchOutput{}
		out.Body.Funnels = make([]GroupFunnelHeadlineRow, len(list))
		for i, f := range list {
			out.Body.Funnels[i] = GroupFunnelHeadlineRow{ID: f.ID, GroupFunnelHeadline: heads[i]}
		}
		return out, nil
	})
}

// checkGroupFunnel validates f against group g (semantic.CheckGroupFunnel, with the goals its goal steps name):
// 422 with the reason.
func (h *handlers) checkGroupFunnel(ctx context.Context, g sites.Group, f sites.GroupFunnel) error {
	var goals []sites.Goal
	for _, s := range f.Steps {
		if s.GoalID == 0 || h.o.Goals == nil || !slices.Contains(g.SiteIDs, s.SiteID) {
			continue
		}
		goal, err := h.o.Goals.GetGoal(ctx, g.OrgID, s.SiteID, s.GoalID)
		if errors.Is(err, sites.ErrGoalNotFound) {
			continue // CheckGroupFunnel names the step
		}
		if err != nil {
			return goalError(ctx, err)
		}
		goals = append(goals, goal)
	}
	if err := semantic.CheckGroupFunnel(f.Steps, f.WindowDays, g.SiteIDs, goals); err != nil {
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
	}
	return nil
}
