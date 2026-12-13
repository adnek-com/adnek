package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// TrackingStore reads and writes a site's custom dimensions and site search parameters.
// Errors are sites.ErrDimensionNotFound, sites.ErrDimensionExists, sites.ErrInvalidDimension, sites.ErrSiteNotFound
// and sites.ErrInvalidSearchParams.
type TrackingStore interface {
	ListCustomDimensions(ctx context.Context, orgID, siteID uint32) ([]sites.CustomDimension, error)
	GetCustomDimension(ctx context.Context, orgID, siteID uint32, id int64) (sites.CustomDimension, error)
	CreateCustomDimension(ctx context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error)
	UpdateCustomDimension(ctx context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error)
	DeleteCustomDimension(ctx context.Context, orgID, siteID uint32, id int64) error
	GetSearchParams(ctx context.Context, orgID, siteID uint32) ([]string, error)
	UpdateSearchParams(ctx context.Context, orgID, siteID uint32, params []string) ([]string, error)
}

// CustomDimension is a custom dimension plus the dimension id to query it with.
type CustomDimension struct {
	sites.CustomDimension
	Dimension string `json:"dimension" readOnly:"true" doc:"Dimension id for queries and filters: props.<key> (action scope) or visit_props.<key> (visit scope)."`
}

// CustomDimensionFields are the writable fields of a custom dimension.
type CustomDimensionFields struct {
	Name        string `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique per site."`
	Key         string `json:"key" pattern:"^[A-Za-z0-9_.-]{1,64}$" doc:"Prop key sent by the tracker, e.g. plan or dimension1; unique per site."`
	Scope       string `json:"scope" enum:"visit,action" doc:"action: per action; visit: the visit's first non-empty value."`
	Description string `json:"description,omitempty" maxLength:"500"`
	Active      *bool  `json:"active,omitempty" doc:"Default true."`
}

// CustomDimensionPatch changes some fields; omitted fields stay.
type CustomDimensionPatch struct {
	Name        *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Key         *string `json:"key,omitempty" pattern:"^[A-Za-z0-9_.-]{1,64}$"`
	Scope       *string `json:"scope,omitempty" enum:"visit,action"`
	Description *string `json:"description,omitempty" maxLength:"500"`
	Active      *bool   `json:"active,omitempty"`
}

// CustomDimensionsOutput is the response of listCustomDimensions.
type CustomDimensionsOutput struct {
	Body struct {
		Dimensions []CustomDimension `json:"dimensions" nullable:"false"`
	}
}

// CustomDimensionOutput is the response of createCustomDimension and updateCustomDimension.
type CustomDimensionOutput struct {
	Body CustomDimension
}

// CustomDimensionCreateInput is the request of createCustomDimension.
type CustomDimensionCreateInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body CustomDimensionFields
}

// CustomDimensionInput addresses one custom dimension of a site.
type CustomDimensionInput struct {
	ID          uint32 `path:"id" doc:"The website, app or group (site id)"`
	DimensionID int64  `path:"dimensionId" doc:"Custom dimension id"`
}

// CustomDimensionPatchInput is the request of updateCustomDimension.
type CustomDimensionPatchInput struct {
	CustomDimensionInput
	Body CustomDimensionPatch
}

// SiteSearch is a site's site search configuration.
type SiteSearch struct {
	Params        []string `json:"params" nullable:"false" maxItems:"20" doc:"Query parameter names (case-insensitive) whose value marks a pageview as a site search; empty: no detection from URLs."`
	DefaultParams []string `json:"default_params" nullable:"false" readOnly:"true" doc:"The parameters of a new site."`
}

// SiteSearchOutput is the response of getSiteSearch and updateSiteSearch.
type SiteSearchOutput struct {
	Body SiteSearch
}

// SiteSearchInput is the request of updateSiteSearch.
type SiteSearchInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body struct {
		Params []string `json:"params" nullable:"false" maxItems:"20" doc:"Replaces the stored list."`
	}
}

const customDimensionsDescription = "Custom dimensions name the custom props a site sends (adnek('event', name, {props}), " +
	"Matomo dimensionN) and say how reports read them: action scope per action (dimension props.<key>), visit scope as " +
	"the visit's first non-empty value (visit_props.<key>). Props are always stored, so a new dimension reports past data too."

func registerTracking(api huma.API, h *handlers) {
	o := h.o
	site := func(ctx context.Context, perm authz.Permission, id uint32) (uint32, error) {
		_, s, err := h.site(ctx, perm, id)
		if err == nil && o.Tracking == nil {
			err = huma.Error503ServiceUnavailable("tracking settings are not available")
		}
		return s.OrgID, err
	}
	wrap := func(d sites.CustomDimension) CustomDimension {
		return CustomDimension{CustomDimension: d, Dimension: d.DimensionID()}
	}
	auditDim := func(ctx context.Context, orgID uint32, action string, d sites.CustomDimension) {
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: d.SiteID, Action: action, TargetType: "custom_dimension",
			TargetID: strconv.FormatInt(d.ID, 10), Details: map[string]any{"name": d.Name, "key": d.Key, "scope": d.Scope, "active": d.Active}})
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listCustomDimensions", Method: http.MethodGet, Path: "/api/v1/sites/{id}/custom-dimensions",
		Summary: "List the custom dimensions of a site", Description: "Active first, then by name. " + customDimensionsDescription,
		Tags: []string{"tracking"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*CustomDimensionsOutput, error) {
		orgID, err := site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.Tracking.ListCustomDimensions(ctx, orgID, in.ID)
		if err != nil {
			return nil, trackingError(ctx, err)
		}
		out := &CustomDimensionsOutput{}
		out.Body.Dimensions = make([]CustomDimension, len(list))
		for i, d := range list {
			out.Body.Dimensions[i] = wrap(d)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createCustomDimension", Method: http.MethodPost, Path: "/api/v1/sites/{id}/custom-dimensions",
		DefaultStatus: http.StatusCreated, Summary: "Create a custom dimension", Description: customDimensionsDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *CustomDimensionCreateInput) (*CustomDimensionOutput, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		d, err := o.Tracking.CreateCustomDimension(ctx, orgID, sites.CustomDimension{SiteID: in.ID, Name: b.Name, Key: b.Key,
			Scope: b.Scope, Description: b.Description, Active: b.Active == nil || *b.Active})
		if err != nil {
			return nil, trackingError(ctx, err)
		}
		auditDim(ctx, orgID, "custom_dimension.created", d)
		return &CustomDimensionOutput{Body: wrap(d)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateCustomDimension", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/custom-dimensions/{dimensionId}",
		Summary: "Change, deactivate or reactivate a custom dimension", Description: "Omitted fields stay as they are. " + customDimensionsDescription,
		Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *CustomDimensionPatchInput) (*CustomDimensionOutput, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		d, err := o.Tracking.GetCustomDimension(ctx, orgID, in.ID, in.DimensionID)
		if err != nil {
			return nil, trackingError(ctx, err)
		}
		b := in.Body
		set(&d.Name, b.Name)
		set(&d.Key, b.Key)
		set(&d.Scope, b.Scope)
		set(&d.Description, b.Description)
		set(&d.Active, b.Active)
		if d, err = o.Tracking.UpdateCustomDimension(ctx, orgID, d); err != nil {
			return nil, trackingError(ctx, err)
		}
		auditDim(ctx, orgID, "custom_dimension.updated", d)
		return &CustomDimensionOutput{Body: wrap(d)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteCustomDimension", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/custom-dimensions/{dimensionId}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete a custom dimension",
		Description: "The stored props stay (they belong to the events); only the name and scope go. Prefer deactivating.",
		Tags:        []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *CustomDimensionInput) (*struct{}, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		d, err := o.Tracking.GetCustomDimension(ctx, orgID, in.ID, in.DimensionID)
		if err == nil {
			err = o.Tracking.DeleteCustomDimension(ctx, orgID, in.ID, in.DimensionID)
		}
		if err != nil {
			return nil, trackingError(ctx, err)
		}
		auditDim(ctx, orgID, "custom_dimension.deleted", d)
		return nil, nil
	})

	searchOut := func(ctx context.Context, p []string, err error) (*SiteSearchOutput, error) {
		if err != nil {
			return nil, trackingError(ctx, err)
		}
		return &SiteSearchOutput{Body: SiteSearch{Params: p, DefaultParams: sites.DefaultSearchParams}}, nil
	}
	const searchDescription = "A pageview whose URL carries one of these parameters with a value is a site search " +
		"(keyword = the value; metrics searches, no_result_searches, dimension search_keyword). adnek('search', keyword, " +
		"category, count) tracks searches without URL parameters and with result counts. Applies within the site refresh interval."

	huma.Register(api, op(huma.Operation{
		OperationID: "getSiteSearch", Method: http.MethodGet, Path: "/api/v1/sites/{id}/site-search",
		Summary: "Get a site's site search parameters", Description: searchDescription, Tags: []string{"tracking"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*SiteSearchOutput, error) {
		orgID, err := site(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		p, err := o.Tracking.GetSearchParams(ctx, orgID, in.ID)
		return searchOut(ctx, p, err)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSiteSearch", Method: http.MethodPut, Path: "/api/v1/sites/{id}/site-search",
		Summary: "Set a site's site search parameters", Description: searchDescription, Tags: []string{"tracking"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *SiteSearchInput) (*SiteSearchOutput, error) {
		orgID, err := site(ctx, authz.SitesManage, in.ID)
		if err != nil {
			return nil, err
		}
		p, err := o.Tracking.UpdateSearchParams(ctx, orgID, in.ID, in.Body.Params)
		if err == nil {
			h.audit(ctx, audit.Event{OrgID: orgID, SiteID: in.ID, Action: "site.search_params_changed", TargetType: "site",
				TargetID: strconv.FormatUint(uint64(in.ID), 10), Details: map[string]any{"params": p}})
			if o.SitesChanged != nil { // the collector detects searches with the new list right away
				o.SitesChanged()
			}
		}
		return searchOut(ctx, p, err)
	})
}

// trackingError maps store errors to problem responses.
func trackingError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrDimensionNotFound):
		return huma.Error404NotFound("custom dimension not found")
	case errors.Is(err, sites.ErrSiteNotFound):
		return huma.Error404NotFound("site not found")
	case errors.Is(err, sites.ErrDimensionExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, sites.ErrInvalidDimension), errors.Is(err, sites.ErrInvalidSearchParams):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "tracking store", "err", fmt.Sprint(err))
	return huma.Error500InternalServerError("tracking settings operation failed")
}
