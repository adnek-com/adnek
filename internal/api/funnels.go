package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// FunnelStore reads and writes an org's funnels. Writes validate the funnel; errors are sites.ErrFunnelNotFound,
// sites.ErrFunnelExists and sites.ErrInvalidFunnel.
type FunnelStore interface {
	ListFunnelsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Funnel, error)
	GetFunnel(ctx context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error)
	CreateFunnel(ctx context.Context, f sites.Funnel) (sites.Funnel, error)
	UpdateFunnel(ctx context.Context, f sites.Funnel) (sites.Funnel, error)
	DeleteFunnel(ctx context.Context, orgID, siteID uint32, id int64) error
}

// FunnelFields are the writable fields of a new funnel.
type FunnelFields struct {
	Name string `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique per site."`
	sites.FunnelDefinition
}

// FunnelPatch changes some fields of a funnel; omitted fields stay as they are.
type FunnelPatch struct {
	Name          *string             `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Steps         *[]sites.FunnelStep `json:"steps,omitempty" minItems:"2" maxItems:"10" doc:"Replaces all steps."`
	WindowSeconds *int                `json:"window_seconds,omitempty" minimum:"0" maximum:"2592000"`
	Mode          *string             `json:"mode,omitempty" enum:"same_visit,across_visits"`
	StrictOrder   *bool               `json:"strict_order,omitempty"`
	Archived      *bool               `json:"archived,omitempty" doc:"Archive (true) or restore (false) the funnel."`
}

// FunnelsOutput is the response of listFunnels.
type FunnelsOutput struct {
	Body struct {
		Funnels []sites.Funnel `json:"funnels" nullable:"false"`
	}
}

// FunnelOutput is the response of getFunnel, createFunnel and updateFunnel.
type FunnelOutput struct {
	Body sites.Funnel
}

// FunnelCreateInput is the request of createFunnel.
type FunnelCreateInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body FunnelFields
}

// FunnelInput addresses one funnel of a site.
type FunnelInput struct {
	ID       uint32 `path:"id" doc:"The website, app or group (site id)"`
	FunnelID int64  `path:"funnelId" doc:"Funnel id"`
}

// FunnelPatchInput is the request of updateFunnel.
type FunnelPatchInput struct {
	FunnelInput
	Body FunnelPatch
}

// FunnelRunInput is the request of runFunnel.
type FunnelRunInput struct {
	FunnelInput
	Body semantic.FunnelRun
}

// FunnelPreview is an unsaved funnel definition and the period to run it over.
type FunnelPreview struct {
	sites.FunnelDefinition
	semantic.FunnelRun
}

// FunnelPreviewInput is the request of previewFunnel.
type FunnelPreviewInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body FunnelPreview
}

// FunnelBatchBody is the request body of runFunnels.
type FunnelBatchBody struct {
	semantic.FunnelBatchRun
	IDs      []int64 `json:"ids,omitempty" maxItems:"50" doc:"Funnels to run, in this order (max 50); default the site's funnels by name from offset."`
	Offset   int     `json:"offset,omitempty" minimum:"0" doc:"Without ids: skip this many funnels (pagination, 50 per call)."`
	Archived bool    `json:"archived,omitempty" doc:"Without ids: run the archived funnels instead of the active ones."`
}

// FunnelBatchInput is the request of runFunnels.
type FunnelBatchInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body FunnelBatchBody
}

// FunnelHeadlineRow is one funnel of a batch run.
type FunnelHeadlineRow struct {
	ID int64 `json:"id"`
	semantic.FunnelHeadline
}

// FunnelBatchOutput is the response of runFunnels.
type FunnelBatchOutput struct {
	Body struct {
		Funnels    []FunnelHeadlineRow `json:"funnels" nullable:"false"`
		NextOffset *int                `json:"next_offset" doc:"Offset of the next page; null when this was the last one (or ids were given)."`
	}
}

// FunnelResultOutput is the response of runFunnel and previewFunnel.
type FunnelResultOutput struct {
	Body *semantic.FunnelResult
}

const funnelsDescription = "Funnels are ordered steps evaluated at query time on stored events (retroactive): a new or " +
	"edited funnel applies to the whole history. same_visit counts visits, across_visits counts visitors (cookieless " +
	"visitor ids rotate daily). On a group, steps may name a member (site_id; goal steps must) and need stats:read on every " +
	"member; steps on different members need across_visits, which counts people joined by the organization's cross-site " +
	"visitors (with that setting off, each website's or app's visitors are counted apart, so such steps do not chain)."

func registerFunnels(api huma.API, h *handlers) {
	o := h.o
	// site authorizes perm on one site; unknown and invisible sites are 404. A group needs stats:read and perm on
	// every member (403 otherwise, never a partial funnel).
	site := func(ctx context.Context, perm authz.Permission, id uint32) (sites.Site, error) {
		p, s, err := h.site(ctx, perm, id)
		if err == nil && o.Funnels == nil {
			err = huma.Error503ServiceUnavailable("funnels are not available")
		}
		if err == nil && s.Kind == sites.KindGroup {
			_, err = h.groupMembers(ctx, p, s, perm)
		}
		return s, err
	}
	// goalsExist rejects steps on a site outside the funnel's site (a member, for a group) and goal steps whose goal is
	// not a goal of the step's site. A goal step of a group names its member (site_id).
	goalsExist := func(ctx context.Context, s sites.Site, d sites.FunnelDefinition) error {
		members := []uint32{s.ID}
		if s.Kind == sites.KindGroup {
			p, err := principal(ctx)
			if err != nil {
				return err
			}
			if members, err = h.groupMembers(ctx, p, s, authz.StatsRead); err != nil {
				return err
			}
		}
		for i, st := range d.Steps {
			if st.SiteID != 0 && s.Kind != sites.KindGroup {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("step %d: site_id is for funnels of a group; omit it here", i+1))
			}
			if st.SiteID != 0 && !slices.Contains(members, st.SiteID) {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("step %d: site %d is not in this group", i+1, st.SiteID))
			}
			if st.Type != sites.StepGoal {
				continue
			}
			goalSite := s.ID
			if s.Kind == sites.KindGroup {
				if st.SiteID == 0 {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("step %d: a goal step of a group needs site_id, the member the goal belongs to", i+1))
				}
				goalSite = st.SiteID
			}
			if o.Goals == nil {
				continue
			}
			ids := sites.FunnelDefinition{Steps: []sites.FunnelStep{st}}.GoalIDs()
			if len(ids) == 0 { // not a number: the store's validation reports it
				continue
			}
			if _, err := o.Goals.GetGoal(ctx, s.OrgID, goalSite, ids[0]); err != nil {
				if errors.Is(err, sites.ErrGoalNotFound) {
					return huma.Error422UnprocessableEntity(fmt.Sprintf("step %d: goal %d not found on this site", i+1, ids[0]))
				}
				return goalError(ctx, err)
			}
		}
		return nil
	}

	auditFunnel := func(ctx context.Context, s sites.Site, action string, f sites.Funnel) {
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: action, TargetType: "funnel", TargetID: itoa(f.ID),
			Details: map[string]any{"name": f.Name, "steps": len(f.Steps), "archived": f.Archived}})
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listFunnels", Method: http.MethodGet, Path: "/api/v1/sites/{id}/funnels",
		Summary: "List the funnels of a site", Description: "Active funnels first, then archived ones, each by name. " + funnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*FunnelsOutput, error) {
		s, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.Funnels.ListFunnelsBySite(ctx, s.OrgID, s.ID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		out := &FunnelsOutput{}
		out.Body.Funnels = list
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getFunnel", Method: http.MethodGet, Path: "/api/v1/sites/{id}/funnels/{funnelId}",
		Summary: "Get a funnel", Description: funnelsDescription, Tags: []string{"funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *FunnelInput) (*FunnelOutput, error) {
		s, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		f, err := o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		return &FunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createFunnel", Method: http.MethodPost, Path: "/api/v1/sites/{id}/funnels", DefaultStatus: http.StatusCreated,
		Summary: "Create a funnel", Description: funnelsDescription, Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *FunnelCreateInput) (*FunnelOutput, error) {
		s, err := site(ctx, authz.FunnelsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		if err := goalsExist(ctx, s, in.Body.FunnelDefinition); err != nil {
			return nil, err
		}
		f, err := o.Funnels.CreateFunnel(ctx, sites.Funnel{OrgID: s.OrgID, SiteID: s.ID, Name: in.Body.Name, FunnelDefinition: in.Body.FunnelDefinition})
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		auditFunnel(ctx, s, "funnel.created", f)
		return &FunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateFunnel", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/funnels/{funnelId}",
		Summary: "Change, archive or restore a funnel", Description: "Omitted fields stay as they are. " + funnelsDescription,
		Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *FunnelPatchInput) (*FunnelOutput, error) {
		s, err := site(ctx, authz.FunnelsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		f, err := o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		b := in.Body
		set(&f.Name, b.Name)
		set(&f.Steps, b.Steps)
		set(&f.WindowSeconds, b.WindowSeconds)
		set(&f.Mode, b.Mode)
		set(&f.StrictOrder, b.StrictOrder)
		set(&f.Archived, b.Archived)
		if b.Steps != nil {
			if err := goalsExist(ctx, s, f.FunnelDefinition); err != nil {
				return nil, err
			}
		}
		if f, err = o.Funnels.UpdateFunnel(ctx, f); err != nil {
			return nil, funnelError(ctx, err)
		}
		auditFunnel(ctx, s, "funnel.updated", f)
		return &FunnelOutput{Body: f}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteFunnel", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/funnels/{funnelId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a funnel", Description: "Prefer archiving (updateFunnel) to keep it. Funnels store no data, so nothing else is lost.",
		Tags: []string{"funnels"},
	}, string(authz.FunnelsWrite), false), func(ctx context.Context, in *FunnelInput) (*struct{}, error) {
		s, err := site(ctx, authz.FunnelsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		f, err := o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, in.FunnelID) // for the audit entry
		if err == nil {
			err = o.Funnels.DeleteFunnel(ctx, s.OrgID, s.ID, in.FunnelID)
		}
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		auditFunnel(ctx, s, "funnel.deleted", f)
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runFunnel", Method: http.MethodPost, Path: "/api/v1/sites/{id}/funnels/{funnelId}/run",
		Summary: "Run a funnel",
		Description: "Per step: count (visits, or visitors with across_visits), unique visitors, conversion from the previous and " +
			"from the first step, drop-off; optionally per value of one visit-level dimension (breakdown) and for a comparison " +
			"period (previous). " + funnelsDescription,
		Tags: []string{"query", "funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *FunnelRunInput) (*FunnelResultOutput, error) {
		s, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		f, err := o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, in.FunnelID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		return h.runFunnel(ctx, s, f.FunnelDefinition, in.Body)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runFunnels", Method: http.MethodPost, Path: "/api/v1/sites/{id}/funnels/run",
		Summary: "Run several funnels (headlines)",
		Description: "Entered, completed and conversion of up to 50 funnels of a site in one query (the funnel list). " +
			"Each headline equals runFunnel's first and last step; a funnel that cannot be computed (e.g. its goal was " +
			"deleted) has an error instead. Unknown ids are left out. " + funnelsDescription,
		Tags: []string{"query", "funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *FunnelBatchInput) (*FunnelBatchOutput, error) {
		s, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.RunFunnels == nil {
			return nil, huma.Error503ServiceUnavailable("funnels are not available")
		}
		all, err := o.Funnels.ListFunnelsBySite(ctx, s.OrgID, s.ID)
		if err != nil {
			return nil, funnelError(ctx, err)
		}
		b := in.Body
		out := &FunnelBatchOutput{}
		var list []sites.Funnel
		if len(b.IDs) > 0 {
			for _, id := range b.IDs {
				if i := slices.IndexFunc(all, func(f sites.Funnel) bool { return f.ID == id }); i >= 0 {
					list = append(list, all[i])
				}
			}
		} else {
			all = slices.DeleteFunc(all, func(f sites.Funnel) bool { return f.Archived != b.Archived })
			list = all[min(b.Offset, len(all)):]
			if len(list) > semantic.FunnelBatchMax {
				list = list[:semantic.FunnelBatchMax]
				next := b.Offset + semantic.FunnelBatchMax
				out.Body.NextOffset = &next
			}
		}
		scope, err := h.querySites(ctx, []uint32{s.ID})
		if err != nil {
			return nil, err
		}
		q := b.FunnelBatchRun
		if q.Timezone == "" {
			q.Timezone = s.Timezone
		}
		defs := make([]sites.FunnelDefinition, len(list))
		for i, f := range list {
			defs[i] = f.FunnelDefinition
		}
		q.PerSite = h.perSite(ctx, s)
		heads, err := h.o.RunFunnels(ctx, scope, defs, q)
		if err != nil {
			return nil, h.funnelQueryError(ctx, "funnel batch", err)
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "funnel", Details: map[string]any{"site_ids": scope.SiteIDs}})
		}
		out.Body.Funnels = make([]FunnelHeadlineRow, len(list))
		for i, f := range list {
			out.Body.Funnels[i] = FunnelHeadlineRow{ID: f.ID, FunnelHeadline: heads[i]}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "previewFunnel", Method: http.MethodPost, Path: "/api/v1/sites/{id}/funnels/preview",
		Summary: "Run an unsaved funnel",
		Description: "Runs a funnel definition without saving it (the builder's live preview); same result as runFunnel. " +
			funnelsDescription,
		Tags: []string{"query", "funnels"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *FunnelPreviewInput) (*FunnelResultOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		return h.runFunnel(ctx, s, in.Body.FunnelDefinition, in.Body.FunnelRun)
	})
}

// runFunnel computes def for site s within the caller's query scope and maps engine errors.
func (h *handlers) runFunnel(ctx context.Context, s sites.Site, def sites.FunnelDefinition, q semantic.FunnelRun) (*FunnelResultOutput, error) {
	if h.o.RunFunnel == nil {
		return nil, huma.Error503ServiceUnavailable("funnels are not available")
	}
	scope, err := h.querySites(ctx, []uint32{s.ID})
	if err != nil {
		return nil, err
	}
	if q.Timezone == "" {
		q.Timezone = s.Timezone
	}
	q.PerSite = h.perSite(ctx, s)
	res, err := h.o.RunFunnel(ctx, scope, def, q)
	if err != nil {
		return nil, h.funnelQueryError(ctx, "funnel", err)
	}
	check := semantic.Query{Filters: q.Filters}
	if q.Breakdown != "" {
		check.Dimensions = []string{q.Breakdown}
	}
	if h.o.Catalog.VisitorLevel(check) { // every visitor-data access is audited
		h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "funnel",
			Details: map[string]any{"site_ids": scope.SiteIDs}})
	}
	return &FunnelResultOutput{Body: res}, nil
}

// funnelQueryError maps funnel engine errors to problem responses.
func (h *handlers) funnelQueryError(ctx context.Context, what string, err error) error {
	switch {
	case errors.Is(err, semantic.ErrVisitorLevel):
		return decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonVisitorData, Perm: authz.VisitsRead})
	case errors.Is(err, semantic.ErrInvalidQuery):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, querylimit.ErrBusy):
		return busy(err)
	case errors.Is(err, context.DeadlineExceeded):
		return huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range or add filters")
	}
	slog.ErrorContext(ctx, what, "err", err)
	return huma.Error500InternalServerError(what + " failed")
}

// funnelError maps store errors to problem responses.
func funnelError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrFunnelNotFound):
		return errNotFound("funnel")
	case errors.Is(err, sites.ErrFunnelExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, sites.ErrInvalidFunnel):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "funnel store", "err", err)
	return huma.Error500InternalServerError("funnel operation failed")
}
