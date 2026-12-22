package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// DashboardStore reads and writes dashboards and their public share links. Errors are
// sites.ErrDashboardNotFound and sites.ErrInvalidDashboard.
type DashboardStore interface {
	ListDashboards(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Dashboard, error)
	GetDashboard(ctx context.Context, orgID uint32, id int64) (sites.Dashboard, error)
	CreateDashboard(ctx context.Context, d sites.Dashboard) (sites.Dashboard, error)
	UpdateDashboard(ctx context.Context, d sites.Dashboard) (sites.Dashboard, error)
	DeleteDashboard(ctx context.Context, orgID uint32, id int64) error
	ListDashboardShares(ctx context.Context, orgID uint32, dashboardID int64) ([]sites.DashboardShare, error)
	CreateDashboardShare(ctx context.Context, s sites.DashboardShare) (sites.DashboardShare, error)
	RevokeDashboardShare(ctx context.Context, orgID uint32, dashboardID, id int64) (sites.DashboardShare, error)
	DashboardShareByToken(ctx context.Context, tokenHash string) (sites.DashboardShare, sites.Dashboard, error)
}

// Dashboard is a dashboard with what the caller may do with it.
type Dashboard struct {
	sites.Dashboard
	Mine     bool `json:"mine" doc:"You created the dashboard."`
	Editable bool `json:"editable" doc:"You may change or delete it: your own private dashboard, or a shared one with dashboards:write."`
}

// DashboardFields are the fields of a new dashboard.
type DashboardFields struct {
	SiteID     uint32         `json:"site_id" doc:"The site the dashboard is created on; its organization owns the dashboard."`
	AllSites   bool           `json:"all_sites,omitempty" doc:"Offer the dashboard on every site of the organization instead of only site_id."`
	Name       string         `json:"name" minLength:"1" maxLength:"100"`
	Widgets    []sites.Widget `json:"widgets,omitempty" maxItems:"30" doc:"Widgets on the 12-column grid."`
	Visibility string         `json:"visibility" enum:"private,org" doc:"private: only you; org: everyone who can read the site (needs dashboards:write)."`
}

// DashboardPatch changes some fields of a dashboard; omitted fields stay as they are.
type DashboardPatch struct {
	Name       *string         `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Widgets    *[]sites.Widget `json:"widgets,omitempty" maxItems:"30" doc:"Replaces all widgets (layout and specs)."`
	Visibility *string         `json:"visibility,omitempty" enum:"private,org" doc:"Share (org) or unshare (private, back to its creator); needs dashboards:write."`
}

// DashboardsInput is the request of listDashboards.
type DashboardsInput struct {
	SiteID uint32 `query:"site_id" required:"true" doc:"The website, app or group (site id): lists its dashboards and the organization's dashboards for all of them."`
}

// DashboardsOutput is the response of listDashboards.
type DashboardsOutput struct {
	Body struct {
		Dashboards []Dashboard `json:"dashboards" nullable:"false"`
	}
}

// DashboardOutput is the response of the single-dashboard operations.
type DashboardOutput struct {
	Body Dashboard
}

// DashboardInput addresses one dashboard.
type DashboardInput struct {
	ID int64 `path:"id" doc:"Dashboard id"`
}

// DashboardCreateInput is the request of createDashboard.
type DashboardCreateInput struct {
	Body DashboardFields
}

// DashboardPatchInput is the request of updateDashboard.
type DashboardPatchInput struct {
	DashboardInput
	Body DashboardPatch
}

// DashboardDuplicateInput is the request of duplicateDashboard.
type DashboardDuplicateInput struct {
	DashboardInput
	Body *struct {
		Name string `json:"name,omitempty" maxLength:"100" doc:"Name of the copy; default \"Copy of <name>\"."`
	}
}

// ShareFields are the options of a new public link.
type ShareFields struct {
	SiteID        uint32   `json:"site_id,omitempty" doc:"The site the public page shows; required for all-sites dashboards, else the dashboard's site."`
	Period        string   `json:"period,omitempty" enum:"today,7d,30d,90d,month,last-month,12m,custom" default:"30d" doc:"Frozen period: a rolling preset (site time zone) or custom."`
	From          string   `json:"from,omitempty" doc:"custom: first day, YYYY-MM-DD."`
	To            string   `json:"to,omitempty" doc:"custom: last day, YYYY-MM-DD."`
	Compare       string   `json:"compare,omitempty" enum:"previous,year,off" default:"previous"`
	Filter        string   `json:"filter,omitempty" maxLength:"4000" doc:"Frozen filter in the Matomo segment syntax (the UI's f parameter). Visitor-level dimensions are rejected."`
	ExpiresInDays int      `json:"expires_in_days,omitempty" minimum:"0" maximum:"365" default:"90" doc:"Days until the link stops working; 0 = never."`
	EmbedOrigins  []string `json:"embed_origins,omitempty" maxItems:"10" doc:"Origins allowed to embed the page in an iframe (frame-ancestors), e.g. https://example.com or https://*.example.com; empty = not embeddable."`
}

// ShareCreateInput is the request of createDashboardShare.
type ShareCreateInput struct {
	DashboardInput
	Body ShareFields
}

// ShareInput addresses one share link.
type ShareInput struct {
	DashboardInput
	ShareID int64 `path:"share_id" doc:"Share link id"`
}

// SharesOutput is the response of listDashboardShares.
type SharesOutput struct {
	Body struct {
		Shares []sites.DashboardShare `json:"shares" nullable:"false"`
	}
}

// ShareCreatedOutput is the response of createDashboardShare: the only time the token is returned.
type ShareCreatedOutput struct {
	Body struct {
		Share sites.DashboardShare `json:"share"`
		URL   string               `json:"url" doc:"The public page; the token in it is the secret and is not stored (only its hash). A path when ADNEK_BASE_URL is unset."`
		Token string               `json:"token" doc:"The share token (adkd_…); shown once."`
	}
}

// WidgetDataFields are the request of runWidget: one widget spec plus the dashboard's period and filters.
type WidgetDataFields struct {
	From        string            `json:"from" doc:"First day, YYYY-MM-DD."`
	To          string            `json:"to" doc:"Last day, YYYY-MM-DD."`
	CompareFrom string            `json:"compare_from,omitempty" doc:"Comparison period (both or neither)."`
	CompareTo   string            `json:"compare_to,omitempty"`
	Filters     []semantic.Filter `json:"filters,omitempty" maxItems:"20" doc:"Dashboard filters (AND); aggregate dimensions only."`
	Widget      sites.Widget      `json:"widget"`
}

// WidgetDataInput is the request of runWidget.
type WidgetDataInput struct {
	SiteInput
	Body WidgetDataFields
}

// WidgetGoal names a goal of a goals widget.
type WidgetGoal struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// WidgetData is the result of one widget: semantic results by role (which ones are set depends on the type).
type WidgetData struct {
	Current        *semantic.Result `json:"current,omitempty" doc:"kpi/goals: period totals; timeseries: period total; breakdown/map: rows with totals."`
	Previous       *semantic.Result `json:"previous,omitempty" doc:"kpi/goals: totals of the comparison period."`
	Series         *semantic.Result `json:"series,omitempty" doc:"timeseries: one row per bucket."`
	PreviousSeries *semantic.Result `json:"previous_series,omitempty" doc:"timeseries: buckets of the comparison period."`
	Goals          []WidgetGoal     `json:"goals,omitempty" doc:"goals: the goals in metric order."`
	VisitorsNow    *uint64          `json:"visitors_now,omitempty" doc:"realtime: distinct visitors in the last 5 minutes."`
	Error          string           `json:"error,omitempty" doc:"Public dashboards: why this widget has no data."`
}

// WidgetDataOutput is the response of runWidget.
type WidgetDataOutput struct {
	Body WidgetData
}

const dashboardsDescription = "Dashboards are named grids of typed widgets (saved semantic queries). Private dashboards are " +
	"visible to their creator only; shared (org) dashboards to everyone who can read the site and are changed with " +
	"dashboards:write. Another user's private dashboard answers 404."

// goalMetricRe matches the per-goal metric ids (semantic.GoalMetricIDs).
var goalMetricRe = regexp.MustCompile(`^goal:[0-9]{1,18}:(conversions|conversion_rate|revenue)$`)

func registerDashboards(api huma.API, h *handlers) {
	o := h.o
	pub := newPublicDashboards(h)

	huma.Register(api, op(huma.Operation{
		OperationID: "listDashboards", Method: http.MethodGet, Path: "/api/v1/dashboards",
		Summary: "List the dashboards of a site", Description: "Shared dashboards and your private ones, by name. " + dashboardsDescription,
		Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardsInput) (*DashboardsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.SiteID)
		if err == nil {
			err = h.needDashboards()
		}
		if err != nil {
			return nil, err
		}
		list, err := o.Dashboards.ListDashboards(ctx, s.OrgID, s.ID, SegmentOwner(p))
		if err != nil {
			return nil, dashboardError(ctx, err)
		}
		out := &DashboardsOutput{}
		out.Body.Dashboards = make([]Dashboard, len(list))
		for i, d := range list {
			out.Body.Dashboards[i] = dashboardView(p, d, s)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createDashboard", Method: http.MethodPost, Path: "/api/v1/dashboards", DefaultStatus: http.StatusCreated,
		Summary: "Create a dashboard", Description: dashboardsDescription, Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardCreateInput) (*DashboardOutput, error) {
		b := in.Body
		p, s, err := h.site(ctx, authz.StatsRead, b.SiteID)
		if err == nil {
			err = h.needDashboards()
		}
		if err != nil {
			return nil, err
		}
		d := sites.Dashboard{OrgID: s.OrgID, SiteID: &s.ID, Name: b.Name, Widgets: b.Widgets, Visibility: b.Visibility, Owner: SegmentOwner(p)}
		if b.AllSites {
			d.SiteID = nil
		}
		return h.saveNewDashboard(ctx, p, d, s)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getDashboard", Method: http.MethodGet, Path: "/api/v1/dashboards/{id}",
		Summary: "Get a dashboard", Description: dashboardsDescription, Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardInput) (*DashboardOutput, error) {
		p, d, s, err := h.visibleDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return &DashboardOutput{Body: dashboardView(p, d, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateDashboard", Method: http.MethodPatch, Path: "/api/v1/dashboards/{id}",
		Summary: "Rename, change the widgets of, share or unshare a dashboard", Description: "Omitted fields stay as they are. " + dashboardsDescription,
		Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardPatchInput) (*DashboardOutput, error) {
		p, d, s, err := h.editableDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		set(&d.Name, b.Name)
		set(&d.Widgets, b.Widgets)
		if b.Visibility != nil && *b.Visibility != d.Visibility {
			d.Visibility = *b.Visibility
			if err := h.requireSharedDashboard(ctx, p, d, s); err != nil {
				return nil, err
			}
		}
		if err := h.checkWidgets(d.Widgets); err != nil {
			return nil, err
		}
		if d, err = o.Dashboards.UpdateDashboard(ctx, d); err != nil {
			return nil, dashboardError(ctx, err)
		}
		h.auditDashboard(ctx, s, "dashboard.updated", d)
		return &DashboardOutput{Body: dashboardView(p, d, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteDashboard", Method: http.MethodDelete, Path: "/api/v1/dashboards/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a dashboard", Description: "Also revokes its public links. " + dashboardsDescription, Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardInput) (*struct{}, error) {
		_, d, s, err := h.editableDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.Dashboards.DeleteDashboard(ctx, d.OrgID, d.ID); err != nil {
			return nil, dashboardError(ctx, err)
		}
		h.auditDashboard(ctx, s, "dashboard.deleted", d)
		pub.forgetDashboard(d.ID)
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "duplicateDashboard", Method: http.MethodPost, Path: "/api/v1/dashboards/{id}/duplicate", DefaultStatus: http.StatusCreated,
		Summary: "Duplicate a dashboard", Description: "Creates a private copy owned by you on the same site (or all sites). " + dashboardsDescription,
		Tags: []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DashboardDuplicateInput) (*DashboardOutput, error) {
		p, d, s, err := h.visibleDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		name := "Copy of " + d.Name
		if in.Body != nil && strings.TrimSpace(in.Body.Name) != "" {
			name = in.Body.Name
		}
		if r := []rune(name); len(r) > sites.MaxDashboardName {
			name = string(r[:sites.MaxDashboardName])
		}
		cp := sites.Dashboard{OrgID: d.OrgID, SiteID: d.SiteID, Name: name, Widgets: d.Widgets, Visibility: sites.SegmentPrivate, Owner: SegmentOwner(p)}
		return h.saveNewDashboard(ctx, p, cp, s)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runWidget", Method: http.MethodPost, Path: "/api/v1/sites/{id}/widget-data",
		Summary:     "Run one dashboard widget",
		Description: "Executes a widget spec through the semantic layer for a period, optional comparison period and filters, as the dashboard page does for each widget (and the add-widget preview for unsaved ones). Aggregates only.",
		Tags:        []string{"dashboards"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *WidgetDataInput) (*WidgetDataOutput, error) {
		scope, err := h.querySites(ctx, []uint32{in.ID})
		if err != nil {
			return nil, err
		}
		list, err := o.Sites.SitesByIDs(ctx, []uint32{in.ID})
		if err != nil || len(list) == 0 {
			return nil, errNotFound("site")
		}
		b := in.Body
		if err := h.checkWidgets([]sites.Widget{b.Widget}); err != nil {
			return nil, err
		}
		run := widgetRun{scope: scope, site: list[0], period: sites.Range{From: b.From, To: b.To}, filters: b.Filters}
		run.scope.VisitorLevel = false // dashboards are aggregate-only, also for callers with visits:read
		if (b.CompareFrom == "") != (b.CompareTo == "") {
			return nil, huma.Error422UnprocessableEntity("compare_from and compare_to go together")
		}
		if b.CompareFrom != "" {
			run.previous = &sites.Range{From: b.CompareFrom, To: b.CompareTo}
		}
		data, err := h.runWidget(ctx, run, b.Widget)
		if err != nil {
			return nil, widgetError(ctx, err)
		}
		return &WidgetDataOutput{Body: *data}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listDashboardShares", Method: http.MethodGet, Path: "/api/v1/dashboards/{id}/shares",
		Summary: "List the public links of a dashboard", Description: "Active and expired links (not revoked) on sites where you hold shares:manage. Tokens are never returned.",
		Tags: []string{"dashboards"},
	}, string(authz.SharesManage), false), func(ctx context.Context, in *DashboardInput) (*SharesOutput, error) {
		p, d, _, err := h.visibleDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.Dashboards.ListDashboardShares(ctx, d.OrgID, d.ID)
		if err != nil {
			return nil, dashboardError(ctx, err)
		}
		out := &SharesOutput{}
		out.Body.Shares = []sites.DashboardShare{}
		siteIDs := make([]uint32, 0, len(list))
		for _, s := range list {
			siteIDs = append(siteIDs, s.SiteID)
		}
		byID := map[uint32]sites.Site{}
		if len(siteIDs) > 0 {
			ss, err := o.Sites.SitesByIDs(ctx, siteIDs)
			if err != nil {
				return nil, huma.Error500InternalServerError("could not check site access")
			}
			for _, s := range ss {
				byID[s.ID] = s
			}
		}
		allowed := false
		for _, sh := range list {
			s, ok := byID[sh.SiteID]
			if ok && authz.Decide(p, authz.SharesManage, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
				out.Body.Shares = append(out.Body.Shares, sh)
				allowed = true
			}
		}
		if !allowed && len(list) == 0 { // no links: still tell callers without shares:manage that they lack it
			r := authz.Org(d.OrgID)
			if d.SiteID != nil {
				ss, err := o.Sites.SitesByIDs(ctx, []uint32{*d.SiteID})
				if err != nil || len(ss) == 0 {
					return nil, errNotFound("dashboard")
				}
				r = authz.Site(ss[0].OrgID, ss[0].ID, ss[0].VisitorLogEnabled)
			}
			if _, err := h.require(ctx, authz.SharesManage, r); err != nil {
				return nil, err
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createDashboardShare", Method: http.MethodPost, Path: "/api/v1/dashboards/{id}/shares", DefaultStatus: http.StatusCreated,
		Summary: "Create a public link to a dashboard",
		Description: "A read-only page anyone with the link can open, without signing in: the dashboard on one site with a frozen period, " +
			"comparison and filter, aggregates only. The URL is the secret: it is returned once and stored only as a hash. " +
			"Needs shares:manage (never granted to OAuth clients).",
		Tags: []string{"dashboards"},
	}, string(authz.SharesManage), false), func(ctx context.Context, in *ShareCreateInput) (*ShareCreatedOutput, error) {
		_, d, _, err := h.visibleDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		siteID := b.SiteID
		switch {
		case d.SiteID != nil && siteID == 0:
			siteID = *d.SiteID
		case d.SiteID != nil && siteID != *d.SiteID:
			return nil, huma.Error422UnprocessableEntity("site_id must be the dashboard's site")
		case siteID == 0:
			return nil, huma.Error422UnprocessableEntity("site_id is required for all-sites dashboards")
		}
		p, s, err := h.site(ctx, authz.SharesManage, siteID)
		if err != nil {
			return nil, err
		}
		if s.OrgID != d.OrgID {
			return nil, errNotFound("site")
		}
		if b.Filter != "" {
			fs, err := o.Catalog.ParseSegment(b.Filter)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("filter: " + strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
			}
			if o.Catalog.VisitorLevel(semantic.Query{Filters: fs}) {
				return nil, huma.Error422UnprocessableEntity("filter: public links cannot filter by visitor-level dimensions")
			}
		}
		token := iam.NewToken(shareTokenPrefix)
		sh := sites.DashboardShare{OrgID: d.OrgID, DashboardID: d.ID, SiteID: s.ID, TokenHash: iam.HashToken(token),
			Hint: token[len(token)-4:], Period: b.Period, From: b.From, To: b.To, Compare: b.Compare, Filter: b.Filter,
			EmbedOrigins: b.EmbedOrigins, Owner: SegmentOwner(p)}
		if b.ExpiresInDays > 0 {
			exp := time.Now().Add(time.Duration(b.ExpiresInDays) * 24 * time.Hour)
			sh.ExpiresAt = &exp
		}
		if sh, err = o.Dashboards.CreateDashboardShare(ctx, sh); err != nil {
			return nil, dashboardError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "share.created", TargetType: "dashboard_share",
			TargetID: fmt.Sprint(sh.ID), Details: map[string]any{"dashboard_id": d.ID, "period": sh.Period,
				"expires_at": sh.ExpiresAt, "embed_origins": sh.EmbedOrigins}})
		out := &ShareCreatedOutput{}
		out.Body.Share, out.Body.Token = sh, token
		out.Body.URL = strings.TrimSuffix(o.BaseURL, "/") + "/share/d/" + token
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeDashboardShare", Method: http.MethodDelete, Path: "/api/v1/dashboards/{id}/shares/{share_id}", DefaultStatus: http.StatusNoContent,
		Summary: "Revoke a public link", Description: "The link stops working at once on this server and within 60 seconds on every other (response cache).",
		Tags: []string{"dashboards"},
	}, string(authz.SharesManage), false), func(ctx context.Context, in *ShareInput) (*struct{}, error) {
		_, d, _, err := h.visibleDashboard(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		list, err := o.Dashboards.ListDashboardShares(ctx, d.OrgID, d.ID)
		if err != nil {
			return nil, dashboardError(ctx, err)
		}
		i := slices.IndexFunc(list, func(s sites.DashboardShare) bool { return s.ID == in.ShareID })
		if i < 0 {
			return nil, errNotFound("share")
		}
		if _, _, err := h.site(ctx, authz.SharesManage, list[i].SiteID); err != nil {
			return nil, err
		}
		sh, err := o.Dashboards.RevokeDashboardShare(ctx, d.OrgID, d.ID, in.ShareID)
		if err != nil {
			return nil, dashboardError(ctx, err)
		}
		pub.forget(sh.TokenHash)
		h.audit(ctx, audit.Event{OrgID: d.OrgID, SiteID: sh.SiteID, Action: "share.revoked", TargetType: "dashboard_share",
			TargetID: fmt.Sprint(sh.ID), Details: map[string]any{"dashboard_id": d.ID}})
		return nil, nil
	})

	pub.register(api)
}

func (h *handlers) needDashboards() error {
	if h.o.Dashboards == nil {
		return huma.Error503ServiceUnavailable("dashboards are not available")
	}
	return nil
}

// saveNewDashboard authorizes and stores a new dashboard (create and duplicate).
func (h *handlers) saveNewDashboard(ctx context.Context, p authz.Principal, d sites.Dashboard, s sites.Site) (*DashboardOutput, error) {
	if d.Visibility == sites.SegmentPrivate && d.Owner == (sites.Owner{}) {
		return nil, problem(http.StatusForbidden, authz.ReasonRole, "this credential has no user or service account to own a private dashboard")
	}
	if d.Visibility == sites.SegmentOrg {
		if err := h.requireSharedDashboard(ctx, p, d, s); err != nil {
			return nil, err
		}
	}
	if err := h.checkWidgets(d.Widgets); err != nil {
		return nil, err
	}
	d, err := h.o.Dashboards.CreateDashboard(ctx, d)
	if err != nil {
		return nil, dashboardError(ctx, err)
	}
	h.auditDashboard(ctx, s, "dashboard.created", d)
	return &DashboardOutput{Body: dashboardView(p, d, s)}, nil
}

// auditDashboard records a dashboard change; s is its site, zero for an all-sites dashboard opened without one.
func (h *handlers) auditDashboard(ctx context.Context, s sites.Site, action string, d sites.Dashboard) {
	h.audit(ctx, audit.Event{OrgID: d.OrgID, SiteID: s.ID, Action: action, TargetType: "dashboard", TargetID: itoa(d.ID),
		Details: map[string]any{"name": d.Name, "visibility": d.Visibility, "widgets": len(d.Widgets)}})
}

// checkWidgets validates widget specs: structure (sites.Widget.Validate), catalog metric ids, and aggregate-only
// dimensions, so every saved dashboard can be shared publicly.
func (h *handlers) checkWidgets(ws []sites.Widget) error {
	if len(ws) > sites.MaxWidgets {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d widgets", sites.MaxWidgets))
	}
	metrics := map[string]bool{}
	for _, m := range h.o.Catalog.Metrics() {
		metrics[m.ID] = true
	}
	for i := range ws {
		w := &ws[i]
		if err := w.Validate(); err != nil {
			return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), sites.ErrInvalidDashboard.Error()+": "))
		}
		for _, m := range w.Metrics {
			if !metrics[m] && !goalMetricRe.MatchString(m) {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("widget %s: unknown metric %q", w.ID, m))
			}
		}
		if w.Dimension != "" {
			if !slices.ContainsFunc(h.o.Catalog.DimensionsFor(false), func(d semantic.Dimension) bool { return d.ID == w.Dimension }) &&
				!strings.HasPrefix(w.Dimension, "props.") {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("widget %s: dimension %q is unknown or visitor-level", w.ID, w.Dimension))
			}
		}
		if utf8.RuneCountInString(w.Text) > sites.MaxWidgetText {
			return huma.Error422UnprocessableEntity("text too long")
		}
	}
	return nil
}

// dashboardResource is what a dashboard's permissions are checked on: its site, or the org for all-sites ones.
func dashboardResource(d sites.Dashboard, s sites.Site) authz.Resource {
	if d.SiteID == nil {
		return authz.Org(d.OrgID)
	}
	return authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)
}

func dashboardView(p authz.Principal, d sites.Dashboard, s sites.Site) Dashboard {
	mine := d.OwnedBy(SegmentOwner(p))
	editable := mine && d.Visibility == sites.SegmentPrivate
	if d.Visibility == sites.SegmentOrg {
		r := dashboardResource(d, s)
		editable = authz.Decide(p, authz.DashboardsWrite, r).Allowed() && (r.SiteID != 0 || p.Cred.SiteIDs == nil)
	}
	return Dashboard{Dashboard: d, Mine: mine, Editable: editable}
}

// requireSharedDashboard authorizes dashboards:write for a shared dashboard (or a visibility change). All-sites
// dashboards need it on the org, so credentials restricted to some sites cannot change them.
func (h *handlers) requireSharedDashboard(ctx context.Context, p authz.Principal, d sites.Dashboard, s sites.Site) error {
	r := dashboardResource(d, s)
	if r.SiteID == 0 && p.Cred.SiteIDs != nil {
		return problem(http.StatusForbidden, authz.ReasonRole, "a credential restricted to some sites cannot change all-sites shared dashboards")
	}
	_, err := h.require(ctx, authz.DashboardsWrite, r)
	return err
}

// visibleDashboard loads a dashboard the caller may see. Unknown dashboards, other orgs' dashboards, other users'
// private dashboards and dashboards of sites the caller cannot read are the same 404.
func (h *handlers) visibleDashboard(ctx context.Context, id int64) (authz.Principal, sites.Dashboard, sites.Site, error) {
	p, err := principal(ctx)
	if err == nil {
		err = h.needDashboards()
	}
	if err != nil {
		return p, sites.Dashboard{}, sites.Site{}, err
	}
	notFound := errNotFound("dashboard")
	d, err := h.o.Dashboards.GetDashboard(ctx, authz.Tenant(ctx), id) // the org the request is scoped to (pathOrg)
	if err != nil {
		if errors.Is(err, sites.ErrDashboardNotFound) {
			return p, d, sites.Site{}, notFound
		}
		return p, d, sites.Site{}, dashboardError(ctx, err)
	}
	if d.Visibility == sites.SegmentPrivate && !d.OwnedBy(SegmentOwner(p)) {
		return p, d, sites.Site{}, notFound
	}
	var s sites.Site
	var dec authz.Decision
	if d.SiteID == nil {
		dec = authz.Decide(p, authz.OrgRead, authz.Org(d.OrgID))
	} else {
		list, err := h.o.Sites.SitesByIDs(ctx, []uint32{*d.SiteID})
		if err != nil {
			slog.ErrorContext(ctx, "load site", "err", err)
			return p, d, s, huma.Error500InternalServerError("could not check site access")
		}
		if len(list) == 0 {
			return p, d, s, notFound
		}
		s = list[0]
		dec = authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))
	}
	switch dec.Outcome {
	case authz.Allow:
	case authz.NotFound, authz.Forbidden: // a 403 here would confirm the dashboard exists
		return p, d, s, notFound
	default:
		return p, d, s, decisionError(dec)
	}
	h.touchOrg(ctx, p, d.OrgID)
	return p, d, s, nil
}

// editableDashboard is visibleDashboard plus dashboards:write for shared dashboards (403 when visible but not allowed).
func (h *handlers) editableDashboard(ctx context.Context, id int64) (authz.Principal, sites.Dashboard, sites.Site, error) {
	p, d, s, err := h.visibleDashboard(ctx, id)
	if err == nil && d.Visibility == sites.SegmentOrg {
		err = h.requireSharedDashboard(ctx, p, d, s)
	}
	return p, d, s, err
}

// dashboardError maps store errors to problem responses.
func dashboardError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrDashboardNotFound):
		return errNotFound("dashboard")
	case errors.Is(err, sites.ErrInvalidDashboard):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), sites.ErrInvalidDashboard.Error()+": "))
	}
	slog.ErrorContext(ctx, "dashboard store", "err", err)
	return huma.Error500InternalServerError("dashboard operation failed")
}

// widgetError maps semantic-layer errors of a widget run (as runQuery does).
func widgetError(ctx context.Context, err error) error {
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
	slog.ErrorContext(ctx, "run widget", "err", err)
	return huma.Error500InternalServerError("widget failed")
}

// widgetRun is everything a widget needs besides its spec: the authorized scope, the site, the period, the
// optional comparison period and the dashboard filters.
type widgetRun struct {
	scope    semantic.Scope
	site     sites.Site
	period   sites.Range
	previous *sites.Range
	filters  []semantic.Filter
	engine   QueryRunner // nil: Options.Engine (public dashboards: Options.PublicEngine)
}

// runWidget executes one widget through the semantic layer (the only query logic of dashboards; the authenticated
// page and the public endpoint share it). Text widgets have no data.
func (h *handlers) runWidget(ctx context.Context, r widgetRun, w sites.Widget) (*WidgetData, error) {
	tz := r.site.Timezone
	if tz == "" {
		tz = "UTC"
	}
	engine := h.o.Engine
	if r.engine != nil {
		engine = r.engine
	}
	q := func(rg sites.Range, metrics []string, extra func(*semantic.Query)) (*semantic.Result, error) {
		sq := semantic.Query{SiteIDs: slices.Clone(r.scope.SiteIDs), From: rg.From, To: rg.To, Timezone: tz, Metrics: metrics, // a group's members
			Filters: slices.Clone(r.filters)}
		if extra != nil {
			extra(&sq)
		}
		return engine.Run(ctx, r.scope, sq)
	}
	out := &WidgetData{}
	var err error
	switch w.Type {
	case sites.WidgetKPI:
		if out.Current, err = q(r.period, w.Metrics, nil); err == nil && r.previous != nil {
			out.Previous, err = q(*r.previous, w.Metrics, nil)
		}
	case sites.WidgetTimeseries:
		series := func(sq *semantic.Query) { sq.Interval = w.Interval }
		if out.Current, err = q(r.period, w.Metrics, nil); err == nil {
			out.Series, err = q(r.period, w.Metrics, series)
		}
		if err == nil && r.previous != nil {
			out.PreviousSeries, err = q(*r.previous, w.Metrics, series)
		}
	case sites.WidgetBreakdown:
		out.Current, err = q(r.period, w.Metrics, func(sq *semantic.Query) {
			sq.Dimensions, sq.Limit, sq.Totals = []string{w.Dimension}, w.Limit, true
			sq.Sort = []semantic.Sort{{Field: w.Metrics[0], Desc: true}}
		})
	case sites.WidgetMap:
		out.Current, err = q(r.period, w.Metrics, func(sq *semantic.Query) {
			dim := "country"
			if len(w.Geo) == 2 { // a country: its regions
				dim = "region"
				sq.Filters = append(sq.Filters, semantic.Filter{Dimension: "country", Op: "eq", Values: []string{w.Geo}})
			}
			sq.Dimensions, sq.Limit, sq.Totals = []string{dim}, 500, true
			sq.Sort = []semantic.Sort{{Field: w.Metrics[0], Desc: true}}
		})
	case sites.WidgetGoals:
		err = h.runGoalsWidget(ctx, r, w, q, out)
	case sites.WidgetRealtime:
		if h.o.Realtime == nil {
			return nil, errors.New("realtime is not available")
		}
		var snap *semantic.Realtime
		if snap, err = h.o.Realtime.Realtime(ctx, r.site.OrgID, r.site.ID); err == nil {
			n := snap.VisitorsNow
			out.VisitorsNow = &n
		}
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// runGoalsWidget queries conversions and conversion rate of the site's first active goals (one query per period).
func (h *handlers) runGoalsWidget(ctx context.Context, r widgetRun, w sites.Widget,
	q func(sites.Range, []string, func(*semantic.Query)) (*semantic.Result, error), out *WidgetData) error {
	out.Goals = []WidgetGoal{}
	if h.o.Goals == nil {
		return nil
	}
	goals, err := h.o.Goals.ListGoalsBySite(ctx, r.site.OrgID, r.site.ID)
	if err != nil {
		return err
	}
	var metrics []string
	for _, g := range goals {
		if g.Archived || len(out.Goals) >= w.Limit {
			continue
		}
		out.Goals = append(out.Goals, WidgetGoal{ID: g.ID, Name: g.Name})
		ids := semantic.GoalMetricIDs(g.ID)
		metrics = append(metrics, ids[0], ids[1]) // conversions, conversion_rate
	}
	if len(metrics) == 0 {
		return nil
	}
	if out.Current, err = q(r.period, metrics, nil); err == nil && r.previous != nil {
		out.Previous, err = q(*r.previous, metrics, nil)
	}
	return err
}
