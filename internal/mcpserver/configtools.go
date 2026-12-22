package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/fx"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// The configuration and tracking write tools of P2 (MCP concept §7: configuration and tracking integration) and
// apply_config_plan. Like writetools.go: each checks access, reads the current state for adnek's diff and plans the
// /api/v1 requests; the input struct is the field allowlist.

const (
	deleteSegmentDescription = "Delete a segment (id from list_segments): your own private one, or a shared one with segments:write. " +
		"Needs a confirmation (T1)." + writeNote
	saveDashboardDescription = "Create a dashboard of a site, or change one (id from list_dashboards): name, widgets (the complete list on the 12-column grid; omit when changing to keep them) and visibility. " +
		"private (default): only you, runs directly (T0); org: shared with everyone who can read the site, needs dashboards:write and a confirmation (T1)." + writeNote
	deleteDashboardDescription = "Delete a dashboard (id from list_dashboards) and its public links: your own private one, or a shared one with dashboards:write. " +
		"Needs a confirmation (T1)." + writeNote
	saveReportDescription = "Save an Explorer report of a site (a named query definition: metrics, dimensions, interval, filter, chart), or change one (id from list_reports). " +
		"private (default): only you, runs directly (T0); org: shared, needs dashboards:write and a confirmation (T1)." + writeNote
	deleteReportDescription = "Delete a saved report (id from list_reports): your own private one, or a shared one with dashboards:write. " +
		"Needs a confirmation (T1)." + writeNote
	saveFunnelDescription = "Create a funnel of a site, or change one (id from list_funnels): 2-10 ordered steps (paths, events or goals), window and mode; archived true hides it from the overview. " +
		"Funnels apply retroactively. Needs funnels:write and a confirmation (T1)." + writeNote
	deleteFunnelDescription = "Delete a funnel (archive it with save_funnel instead to keep it). Needs funnels:write and a person's approval in adnek (T2)." + writeNote
	saveCalcDescription     = "Create a calculated metric of the organization (a ratio or difference of two catalog metrics, queried as calc:<id>), or change one (id from get_catalog). " +
		"Needs goals:write and a confirmation (T1)." + writeNote
	deleteCalcDescription    = "Delete a calculated metric; saved reports and widgets that use it break. Needs goals:write and a person's approval in adnek (T2)." + writeNote
	saveDimensionDescription = "Create a custom dimension of a site (it names a custom property key and says how reports read it: action or visit scope), or change one (id from list_custom_dimensions). " +
		"Props are always stored, so it reports past data too. Needs sites:manage and a confirmation (T1)." + writeNote
	setSiteSearchDescription = "Set the URL query parameters (up to 20, e.g. q, s, search) whose value marks a pageview as a site search; the complete list. " +
		"Needs sites:manage and a confirmation (T1)." + writeNote
	updateSiteDescription = "Change a website or app: name, domain, timezone, currency, and the query parameters removed from page URLs before storage (excluded_query_params, the complete list). " +
		"Parameters can only be added here; removing one loosens privacy and stays in the web UI. Tracking host and custom JavaScript are not changed here. " +
		"Needs sites:manage and a confirmation (T1); changing the domain or app id (which events are accepted) or a currency without an ECB rate (amounts in other currencies are rejected) " +
		"changes data collection and needs a person's approval in adnek (T2)." + writeNote
	createKeyDescription = "Create a publishable key (adkw_…) for a website or app, optionally limited to origins. Publishable keys are public by design (they end up in the page source or the app); " +
		"result.key holds it. Needs sites:manage and a confirmation (T1)." + writeNote
	revokeKeyDescription = "Revoke a publishable key (id from get_site_state); events sent with it are then rejected. Needs sites:manage and a person's approval in adnek (T2)." + writeNote
	applyPlanDescription = "Apply several configuration or tracking changes in one step: plan is a list of tool calls (save_goal, delete_goal, save_segment, delete_segment, save_dashboard, " +
		"delete_dashboard, save_report, delete_report, save_funnel, delete_funnel, save_calculated_metric, delete_calculated_metric, save_custom_dimension, set_site_search, " +
		"update_site, create_site, create_publishable_key, revoke_publishable_key, update_privacy, update_tracking_config, delete_site, save_alert, delete_alert, " +
		"save_scheduled_report, delete_scheduled_report, save_webhook, delete_webhook, send_test_notification; not request_ingest_token) with their arguments. " +
		"adnek checks and plans all of them first and returns one diff (dry_run: nothing changes); " +
		"the plan then needs one release at the highest tier of its changes: one confirmation (T1), or one approval in adnek for all (T2). " +
		"The changes run in order; if one fails, the ones before it stay and the ones after it do not run (items says which)." + writeNote
)

// shared returns the tier and permission of a change to an object that is private (T0, read access) or shared (T1,
// perm), as segments, dashboards and saved reports are (concept §7).
func shared(vis string, perm authz.Permission) (Tier, authz.Permission) {
	if vis == sites.SegmentOrg {
		return T1, perm
	}
	return T0, authz.StatsRead
}

// removed lists the non-zero fields of v as a diff of a deleted object (After empty).
func removed(v any) []approval.Field {
	out := []approval.Field{}
	for _, f := range fieldsOf(nil, v) {
		out = append(out, approval.Field{Field: f.Field, Before: f.After, BeforeRefs: f.AfterRefs})
	}
	return out
}

func siteBase(s sites.Site) string { return "/api/v1/sites/" + strconv.FormatUint(uint64(s.ID), 10) }

func notFoundIn(what string, id int64, list string) error {
	return deniedError(what + " " + strconv.FormatInt(id, 10) + " not found; call " + list)
}

// get dispatches a GET to the internal API as p and decodes the answer into out (reads for diffs that have no store).
func (t tools) get(ctx context.Context, p authz.Principal, path string, out any) error {
	client, _ := ctx.Value(clientCtxKey{}).(iam.Client)
	d, err := api.Dispatch(ctx, t.o.API, p, client, http.MethodGet, path, nil)
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "dispatch read", "path", path, "err", err)
		return unavailable("could not read the current state")
	case d.Status == http.StatusUnauthorized || d.Status == http.StatusForbidden || d.Status == http.StatusNotFound:
		return deniedError(d.Problem())
	case d.Status >= http.StatusInternalServerError || d.Status == http.StatusTooManyRequests:
		// A transient failure (storage, query limit): an approval is retried later, never closed as stale (API-3).
		slog.ErrorContext(ctx, "dispatch read", "path", path, "status", d.Status, "problem", d.Problem())
		return unavailable("could not read the current state")
	case !d.OK():
		return errors.New(d.Problem())
	}
	return json.Unmarshal(d.Body, out)
}

// ---- Segments

// DeleteSegmentInput is the argument of delete_segment.
type DeleteSegmentInput struct {
	ID int64 `json:"id" jsonschema:"The segment (id from list_segments)."`
	WriteOptions
}

func planDeleteSegment(t tools, ctx context.Context, p authz.Principal, in DeleteSegmentInput) (plan, error) {
	if t.o.Segments == nil {
		return plan{}, errors.New("segments are not available")
	}
	old, err := t.o.Segments.GetSegment(ctx, p.OrgID, in.ID)
	if errors.Is(err, sites.ErrSegmentNotFound) || err == nil && (old.OrgID != p.OrgID ||
		old.Visibility == sites.SegmentPrivate && !old.OwnedBy(api.SegmentOwner(p))) {
		return plan{}, notFoundIn("segment", in.ID, "list_segments")
	}
	if err != nil {
		slog.ErrorContext(ctx, "get segment", "err", err)
		return plan{}, unavailable("could not read the segment")
	}
	_, perm := shared(old.Visibility, authz.SegmentsWrite)
	var siteID uint32
	if old.SiteID != nil {
		if _, err := t.sitesOf(ctx, p, perm, *old.SiteID); err != nil {
			return plan{}, err
		}
		siteID = *old.SiteID
	} else if d := authz.Decide(p, perm, authz.Org(old.OrgID)); !d.Allowed() {
		return plan{}, denied(d, 0)
	}
	before := api.SegmentFields{Name: old.Name, Description: old.Description, Filter: old.Filter, Visibility: old.Visibility}
	return plan{tier: T1, orgID: old.OrgID, summary: "Delete the segment “" + old.Name + "”",
		change: approval.Change{Perm: perm, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "segment", Label: old.Name,
			SiteID: siteID, Fields: removed(before)}, Requests: []approval.Request{{Method: http.MethodDelete,
			Path: "/api/v1/segments/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Dashboards

// SaveDashboardInput is the argument of save_dashboard.
type SaveDashboardInput struct {
	ID         int64          `json:"id,omitempty" jsonschema:"Change this dashboard (id from list_dashboards); omit to create one."`
	SiteID     uint32         `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites) the dashboard is on."`
	AllSites   bool           `json:"all_sites,omitempty" jsonschema:"New dashboards: offer it on every site of the organization."`
	Name       string         `json:"name" jsonschema:"Display name, 1-100 characters."`
	Widgets    []sites.Widget `json:"widgets,omitempty" jsonschema:"Up to 30 widgets on the 12-column grid (as list_dashboards shows them: id, type kpi|timeseries|breakdown|map|goals|realtime|text, x, y, w, h, metrics, dimension, ...). When changing: the complete new list; omit to keep the widgets."`
	Visibility string         `json:"visibility,omitempty" jsonschema:"private (default for new ones): only you; org: everyone who can read the site. When changing: omit to keep it."`
	WriteOptions
}

// DeleteByIDInput is the argument of delete_dashboard and delete_report.
type DeleteByIDInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites) the object is listed on."`
	ID     int64  `json:"id" jsonschema:"The object's id (from list_dashboards or list_reports)."`
	WriteOptions
}

// dashboardOf finds dashboard id among those p sees on site s.
func (t tools) dashboardOf(ctx context.Context, p authz.Principal, s sites.Site, id int64) (sites.Dashboard, error) {
	if t.o.Dashboards == nil {
		return sites.Dashboard{}, errors.New("dashboards are not available")
	}
	list, err := t.o.Dashboards.ListDashboards(ctx, s.OrgID, s.ID, api.SegmentOwner(p))
	if err != nil {
		slog.ErrorContext(ctx, "list dashboards", "err", err)
		return sites.Dashboard{}, unavailable("could not read the dashboards")
	}
	if i := slices.IndexFunc(list, func(d sites.Dashboard) bool { return d.ID == id }); i >= 0 {
		return list[i], nil
	}
	return sites.Dashboard{}, notFoundIn("dashboard", id, "list_dashboards")
}

type dashboardDiff struct {
	Name       string         `json:"name"`
	Widgets    []sites.Widget `json:"widgets"`
	Visibility string         `json:"visibility"`
}

func planDashboard(t tools, ctx context.Context, p authz.Principal, in SaveDashboardInput) (plan, error) {
	if in.ID == 0 {
		vis := cmp.Or(in.Visibility, sites.SegmentPrivate)
		tier, perm := shared(vis, authz.DashboardsWrite)
		list, err := t.sitesOf(ctx, p, perm, in.SiteID)
		if err != nil {
			return plan{}, err
		}
		s := list[0]
		body := api.DashboardFields{SiteID: s.ID, AllSites: in.AllSites, Name: in.Name, Widgets: in.Widgets, Visibility: vis}
		return plan{tier: tier, orgID: s.OrgID, summary: "Create the " + vis + " dashboard “" + in.Name + "” on " + s.Name,
			change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "create", Object: "dashboard", Label: in.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, dashboardDiff{Name: in.Name, Widgets: in.Widgets, Visibility: vis})},
				Requests: []approval.Request{{Method: http.MethodPost, Path: "/api/v1/dashboards", Body: jsonBody(body)}}},
		}, nil
	}
	list, err := t.sitesOf(ctx, p, authz.StatsRead, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.dashboardOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	after := dashboardDiff{Name: in.Name, Widgets: old.Widgets, Visibility: cmp.Or(in.Visibility, old.Visibility)}
	patch := api.DashboardPatch{Name: &in.Name}
	if in.Widgets != nil {
		after.Widgets, patch.Widgets = in.Widgets, &in.Widgets
	}
	if in.Visibility != "" {
		patch.Visibility = &in.Visibility
	}
	tier, perm := shared(sharedEither(old.Visibility, after.Visibility), authz.DashboardsWrite)
	if _, err := t.sitesOf(ctx, p, perm, s.ID); err != nil {
		return plan{}, err
	}
	return plan{tier: tier, orgID: s.OrgID, summary: "Change the dashboard “" + old.Name + "”",
		change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "update", Object: "dashboard", Label: old.Name, SiteID: s.ID,
			Fields: fieldsOf(dashboardDiff{Name: old.Name, Widgets: old.Widgets, Visibility: old.Visibility}, after)},
			Requests: []approval.Request{{Method: http.MethodPatch, Path: "/api/v1/dashboards/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

func planDeleteDashboard(t tools, ctx context.Context, p authz.Principal, in DeleteByIDInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.StatsRead, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.dashboardOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	_, perm := shared(old.Visibility, authz.DashboardsWrite)
	if _, err := t.sitesOf(ctx, p, perm, s.ID); err != nil {
		return plan{}, err
	}
	return plan{tier: T1, orgID: s.OrgID, summary: "Delete the dashboard “" + old.Name + "”",
		change: approval.Change{Perm: perm, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "dashboard", Label: old.Name,
			SiteID: s.ID, Fields: removed(dashboardDiff{Name: old.Name, Widgets: old.Widgets, Visibility: old.Visibility})},
			Requests: []approval.Request{{Method: http.MethodDelete, Path: "/api/v1/dashboards/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// sharedEither is org when either visibility is (changing a shared object, or sharing one, is a shared change).
func sharedEither(a, b string) string {
	if a == sites.SegmentOrg || b == sites.SegmentOrg {
		return sites.SegmentOrg
	}
	return sites.SegmentPrivate
}

// ---- Saved reports

// SaveReportInput is the argument of save_report.
type SaveReportInput struct {
	ID          int64               `json:"id,omitempty" jsonschema:"Change this report (id from list_reports); omit to save a new one."`
	SiteID      uint32              `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Name        string              `json:"name" jsonschema:"Display name, 1-100 characters."`
	Description string              `json:"description,omitempty" jsonschema:"Optional note, at most 500 characters."`
	Definition  ReportDefinitionArg `json:"definition" jsonschema:"The query: metrics (1-10 catalog ids), dimensions (0-3), interval, filter (Matomo segment syntax), sort_field, sort_desc, limit, chart, period, compare."`
	Visibility  string              `json:"visibility,omitempty" jsonschema:"private (default for new ones): only you; org: everyone who can read the site. When changing: omit to keep it."`
	WriteOptions
}

// ReportDefinitionArg is sites.ReportDefinition with every field but metrics optional in the tool schema.
type ReportDefinitionArg struct {
	Metrics    []string `json:"metrics" jsonschema:"Metric ids from get_catalog (1-10); the first drives the chart and the default sort."`
	Dimensions []string `json:"dimensions,omitempty" jsonschema:"Dimension ids to group by (0-3)."`
	Interval   string   `json:"interval,omitempty" jsonschema:"hour, day, week or month: a time series."`
	Filter     string   `json:"filter,omitempty" jsonschema:"Filter in the Matomo segment syntax, e.g. country==DE."`
	SortField  string   `json:"sort_field,omitempty" jsonschema:"A selected metric or dimension id, or date."`
	SortDesc   bool     `json:"sort_desc,omitempty"`
	Limit      int      `json:"limit,omitempty" jsonschema:"Rows, default 50, at most 1000."`
	Chart      string   `json:"chart,omitempty" jsonschema:"auto, table, bar, line or heatmap."`
	Period     string   `json:"period,omitempty" jsonschema:"A pinned rolling period (today, 7d, 30d, 90d, month, last-month, 12m); empty: the viewer's range."`
	Compare    bool     `json:"compare,omitempty" jsonschema:"Show the previous period next to the current one."`
}

type reportDiff struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Definition  sites.ReportDefinition `json:"definition"`
	Visibility  string                 `json:"visibility"`
}

// reportOf finds saved report id among those p sees on site s.
func (t tools) reportOf(ctx context.Context, p authz.Principal, s sites.Site, id int64) (sites.CustomReport, error) {
	if t.o.Explore == nil {
		return sites.CustomReport{}, errors.New("saved reports are not available")
	}
	list, err := t.o.Explore.ListCustomReports(ctx, s.OrgID, s.ID, api.SegmentOwner(p))
	if err != nil {
		slog.ErrorContext(ctx, "list reports", "err", err)
		return sites.CustomReport{}, unavailable("could not read the saved reports")
	}
	if i := slices.IndexFunc(list, func(r sites.CustomReport) bool { return r.ID == id }); i >= 0 {
		return list[i], nil
	}
	return sites.CustomReport{}, notFoundIn("report", id, "list_reports")
}

func planReport(t tools, ctx context.Context, p authz.Principal, in SaveReportInput) (plan, error) {
	def := sites.ReportDefinition(in.Definition)
	if in.ID == 0 {
		vis := cmp.Or(in.Visibility, sites.SegmentPrivate)
		tier, perm := shared(vis, authz.DashboardsWrite)
		list, err := t.sitesOf(ctx, p, perm, in.SiteID)
		if err != nil {
			return plan{}, err
		}
		s := list[0]
		body := api.CustomReportFields{SiteID: s.ID, Name: in.Name, Description: in.Description, Definition: def, Visibility: vis}
		return plan{tier: tier, orgID: s.OrgID, summary: "Save the " + vis + " report “" + in.Name + "” on " + s.Name,
			change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "create", Object: "report", Label: in.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, reportDiff{Name: in.Name, Description: in.Description, Definition: def, Visibility: vis})},
				Requests: []approval.Request{{Method: http.MethodPost, Path: "/api/v1/custom-reports", Body: jsonBody(body)}}},
		}, nil
	}
	list, err := t.sitesOf(ctx, p, authz.StatsRead, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.reportOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	after := reportDiff{Name: in.Name, Description: in.Description, Definition: def, Visibility: cmp.Or(in.Visibility, old.Visibility)}
	patch := api.CustomReportPatch{Name: &in.Name, Description: &in.Description, Definition: &def}
	if in.Visibility != "" {
		patch.Visibility = &in.Visibility
	}
	tier, perm := shared(sharedEither(old.Visibility, after.Visibility), authz.DashboardsWrite)
	if _, err := t.sitesOf(ctx, p, perm, s.ID); err != nil {
		return plan{}, err
	}
	return plan{tier: tier, orgID: s.OrgID, summary: "Change the saved report “" + old.Name + "”",
		change: approval.Change{Perm: perm, Diff: approval.Diff{Action: "update", Object: "report", Label: old.Name, SiteID: s.ID,
			Fields: fieldsOf(reportDiff{Name: old.Name, Description: old.Description, Definition: old.Definition, Visibility: old.Visibility}, after)},
			Requests: []approval.Request{{Method: http.MethodPatch, Path: "/api/v1/custom-reports/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

func planDeleteReport(t tools, ctx context.Context, p authz.Principal, in DeleteByIDInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.StatsRead, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.reportOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	_, perm := shared(old.Visibility, authz.DashboardsWrite)
	if _, err := t.sitesOf(ctx, p, perm, s.ID); err != nil {
		return plan{}, err
	}
	return plan{tier: T1, orgID: s.OrgID, summary: "Delete the saved report “" + old.Name + "”",
		change: approval.Change{Perm: perm, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "report", Label: old.Name, SiteID: s.ID,
			Fields: removed(reportDiff{Name: old.Name, Description: old.Description, Definition: old.Definition, Visibility: old.Visibility})},
			Requests: []approval.Request{{Method: http.MethodDelete, Path: "/api/v1/custom-reports/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Funnels

// SaveFunnelInput is the argument of save_funnel.
type SaveFunnelInput struct {
	ID     int64  `json:"id,omitempty" jsonschema:"Change this funnel (id from list_funnels); omit to create one."`
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Name   string `json:"name" jsonschema:"Display name, unique per site, 1-100 characters."`
	FunnelDefinitionArg
	Archived *bool `json:"archived,omitempty" jsonschema:"When changing: true archives the funnel (hidden from the overview, kept), false restores it."`
	WriteOptions
}

// DeleteSiteObjectInput is the argument of delete_funnel and revoke_publishable_key.
type DeleteSiteObjectInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	ID     int64  `json:"id" jsonschema:"The object's id (from list_funnels, or the publishable key's id from get_site_state)."`
	WriteOptions
}

// FunnelDefinitionArg is sites.FunnelDefinition with the optional fields optional in the tool schema.
type FunnelDefinitionArg struct {
	Steps         []sites.FunnelStep `json:"steps" jsonschema:"2-10 ordered steps: {type: path_equals|path_starts_with|path_contains|path_matches|event_name|goal_id, value, label?, conditions?}."`
	WindowSeconds int                `json:"window_seconds,omitempty" jsonschema:"Max seconds from the first to the last step; 0 (default) = the whole visit; across_visits needs 60-2592000."`
	Mode          string             `json:"mode,omitempty" jsonschema:"same_visit (default; counts visits) or across_visits (counts visitors)."`
	StrictOrder   bool               `json:"strict_order,omitempty" jsonschema:"true: each step must be the next pageview after the previous one."`
}

type funnelDiff struct {
	Name string `json:"name"`
	sites.FunnelDefinition
	Archived bool `json:"archived"`
}

func (t tools) funnelOf(ctx context.Context, s sites.Site, id int64) (sites.Funnel, error) {
	if t.o.Funnels == nil {
		return sites.Funnel{}, errors.New("funnels are not available")
	}
	f, err := t.o.Funnels.GetFunnel(ctx, s.OrgID, s.ID, id)
	if errors.Is(err, sites.ErrFunnelNotFound) {
		return f, notFoundIn("funnel", id, "list_funnels")
	}
	if err != nil {
		slog.ErrorContext(ctx, "get funnel", "err", err)
		return f, unavailable("could not read the funnel")
	}
	return f, nil
}

func planFunnel(t tools, ctx context.Context, p authz.Principal, in SaveFunnelInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.FunnelsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	base := siteBase(s) + "/funnels"
	if in.ID == 0 {
		if in.Archived != nil {
			return plan{}, errors.New("archived is for changing a funnel")
		}
		body := api.FunnelFields{Name: in.Name, FunnelDefinition: sites.FunnelDefinition(in.FunnelDefinitionArg)}
		return plan{tier: T1, orgID: s.OrgID, summary: "Create the funnel “" + in.Name + "” on " + s.Name,
			change: approval.Change{Perm: authz.FunnelsWrite, Diff: approval.Diff{Action: "create", Object: "funnel", Label: in.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, funnelDiff{Name: in.Name, FunnelDefinition: sites.FunnelDefinition(in.FunnelDefinitionArg)})},
				Requests: []approval.Request{{Method: http.MethodPost, Path: base, Body: jsonBody(body)}}},
		}, nil
	}
	old, err := t.funnelOf(ctx, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	after := funnelDiff{Name: in.Name, FunnelDefinition: sites.FunnelDefinition(in.FunnelDefinitionArg), Archived: old.Archived}
	if in.Archived != nil {
		after.Archived = *in.Archived
	}
	patch := api.FunnelPatch{Name: &in.Name, Steps: &in.Steps, WindowSeconds: &in.WindowSeconds, StrictOrder: &in.StrictOrder,
		Archived: in.Archived}
	if in.Mode != "" {
		patch.Mode = &in.Mode
	} else {
		after.Mode = old.Mode
	}
	return plan{tier: T1, orgID: s.OrgID, summary: "Change the funnel “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.FunnelsWrite, Diff: approval.Diff{Action: "update", Object: "funnel", Label: old.Name, SiteID: s.ID,
			Fields: fieldsOf(funnelDiff{Name: old.Name, FunnelDefinition: old.FunnelDefinition, Archived: old.Archived}, after)},
			Requests: []approval.Request{{Method: http.MethodPatch, Path: base + "/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

func planDeleteFunnel(t tools, ctx context.Context, p authz.Principal, in DeleteSiteObjectInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.FunnelsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.funnelOf(ctx, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	// ponytail: T2 until funnels have a soft delete (concept §7); archiving (save_funnel) is the reversible way.
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete the funnel “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.FunnelsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "funnel", Label: old.Name,
			SiteID: s.ID, Fields: removed(funnelDiff{Name: old.Name, FunnelDefinition: old.FunnelDefinition, Archived: old.Archived})},
			Requests: []approval.Request{{Method: http.MethodDelete, Path: siteBase(s) + "/funnels/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Calculated metrics

// SaveCalcMetricInput is the argument of save_calculated_metric.
type SaveCalcMetricInput struct {
	ID      int64  `json:"id,omitempty" jsonschema:"Change this calculated metric (the number of its id calc:<id> in get_catalog); omit to create one."`
	Name    string `json:"name" jsonschema:"Display name, unique per organization, 1-100 characters."`
	Op      string `json:"op" jsonschema:"ratio (metric_a / metric_b) or difference (metric_a - metric_b)."`
	MetricA string `json:"metric_a" jsonschema:"A catalog metric id (get_catalog), goal:<id>:<kind> or sum:/avg:props.<key>; no calculated metric."`
	MetricB string `json:"metric_b" jsonschema:"The second metric id, as metric_a."`
	Format  string `json:"format" jsonschema:"number, percent (a ratio times 100) or currency (site currency)."`
	WriteOptions
}

// DeleteCalcMetricInput is the argument of delete_calculated_metric.
type DeleteCalcMetricInput struct {
	ID int64 `json:"id" jsonschema:"The number of the metric's id calc:<id> in get_catalog."`
	WriteOptions
}

func (t tools) calcOf(ctx context.Context, p authz.Principal, id int64) (sites.CalculatedMetric, error) {
	if t.o.CalcMetrics == nil {
		return sites.CalculatedMetric{}, errors.New("calculated metrics are not available")
	}
	list, err := t.o.CalcMetrics.ListCalculatedMetrics(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "list calculated metrics", "err", err)
		return sites.CalculatedMetric{}, unavailable("could not read the calculated metrics")
	}
	if i := slices.IndexFunc(list, func(m sites.CalculatedMetric) bool { return m.ID == id }); i >= 0 {
		return list[i], nil
	}
	return sites.CalculatedMetric{}, notFoundIn("calculated metric", id, "get_catalog")
}

func calcPath(orgID uint32) string {
	return "/api/v1/orgs/" + strconv.FormatUint(uint64(orgID), 10) + "/calculated-metrics"
}

func planCalc(t tools, ctx context.Context, p authz.Principal, in SaveCalcMetricInput) (plan, error) {
	if d := authz.Decide(p, authz.GoalsWrite, authz.Org(p.OrgID)); !d.Allowed() {
		return plan{}, denied(d, 0)
	}
	f := api.CalcMetricFields{Name: in.Name, Op: in.Op, MetricA: in.MetricA, MetricB: in.MetricB, Format: in.Format}
	if in.ID == 0 {
		return plan{tier: T1, orgID: p.OrgID, summary: "Create the calculated metric “" + in.Name + "”",
			change: approval.Change{Perm: authz.GoalsWrite, Diff: approval.Diff{Action: "create", Object: "calculated_metric", Label: in.Name,
				Fields: fieldsOf(nil, f)}, Requests: []approval.Request{{Method: http.MethodPost, Path: calcPath(p.OrgID), Body: jsonBody(f)}}},
		}, nil
	}
	old, err := t.calcOf(ctx, p, in.ID)
	if err != nil {
		return plan{}, err
	}
	before := api.CalcMetricFields{Name: old.Name, Op: old.Op, MetricA: old.MetricA, MetricB: old.MetricB, Format: old.Format}
	patch := api.CalcMetricPatch{Name: &f.Name, Op: &f.Op, MetricA: &f.MetricA, MetricB: &f.MetricB, Format: &f.Format}
	return plan{tier: T1, orgID: p.OrgID, summary: "Change the calculated metric “" + old.Name + "”",
		change: approval.Change{Perm: authz.GoalsWrite, Diff: approval.Diff{Action: "update", Object: "calculated_metric", Label: old.Name,
			Fields: fieldsOf(before, f)}, Requests: []approval.Request{{Method: http.MethodPatch,
			Path: calcPath(p.OrgID) + "/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

func planDeleteCalc(t tools, ctx context.Context, p authz.Principal, in DeleteCalcMetricInput) (plan, error) {
	if d := authz.Decide(p, authz.GoalsWrite, authz.Org(p.OrgID)); !d.Allowed() {
		return plan{}, denied(d, 0)
	}
	old, err := t.calcOf(ctx, p, in.ID)
	if err != nil {
		return plan{}, err
	}
	before := api.CalcMetricFields{Name: old.Name, Op: old.Op, MetricA: old.MetricA, MetricB: old.MetricB, Format: old.Format}
	// ponytail: T2 until calculated metrics have a soft delete (concept §7).
	return plan{tier: T2, orgID: p.OrgID, summary: "Delete the calculated metric “" + old.Name + "”",
		change: approval.Change{Perm: authz.GoalsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "calculated_metric",
			Label: old.Name, Fields: removed(before)}, Requests: []approval.Request{{Method: http.MethodDelete,
			Path: calcPath(p.OrgID) + "/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Tracking settings

// SaveCustomDimensionInput is the argument of save_custom_dimension.
type SaveCustomDimensionInput struct {
	ID          int64  `json:"id,omitempty" jsonschema:"Change this custom dimension (id from list_custom_dimensions); omit to create one."`
	SiteID      uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Name        string `json:"name" jsonschema:"Display name, unique per site, 1-100 characters."`
	Key         string `json:"key" jsonschema:"The custom property key the tracker sends, e.g. plan or dimension1 (letters, digits, _ . -; at most 64)."`
	Scope       string `json:"scope" jsonschema:"action: per action (dimension props.<key>); visit: the visit's first non-empty value (visit_props.<key>)."`
	Description string `json:"description,omitempty" jsonschema:"Optional note, at most 500 characters."`
	Active      *bool  `json:"active,omitempty" jsonschema:"false deactivates it (default true)."`
	WriteOptions
}

type dimensionDiff struct {
	Name        string `json:"name"`
	Key         string `json:"key"`
	Scope       string `json:"scope"`
	Description string `json:"description"`
	Active      bool   `json:"active"`
}

func planDimension(t tools, ctx context.Context, p authz.Principal, in SaveCustomDimensionInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	base := siteBase(s) + "/custom-dimensions"
	active := in.Active == nil || *in.Active
	after := dimensionDiff{Name: in.Name, Key: in.Key, Scope: in.Scope, Description: in.Description, Active: active}
	if in.ID == 0 {
		body := api.CustomDimensionFields{Name: in.Name, Key: in.Key, Scope: in.Scope, Description: in.Description, Active: in.Active}
		return plan{tier: T1, orgID: s.OrgID, summary: "Create the custom dimension “" + in.Name + "” (" + in.Key + ") on " + s.Name,
			change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "create", Object: "custom_dimension", Label: in.Name,
				SiteID: s.ID, Fields: fieldsOf(nil, after)}, Requests: []approval.Request{{Method: http.MethodPost, Path: base, Body: jsonBody(body)}}},
		}, nil
	}
	if t.o.Dimensions == nil {
		return plan{}, errors.New("custom dimensions are not available")
	}
	dims, err := t.o.Dimensions.ListCustomDimensions(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "list custom dimensions", "err", err)
		return plan{}, unavailable("could not read the custom dimensions")
	}
	i := slices.IndexFunc(dims, func(d sites.CustomDimension) bool { return d.ID == in.ID })
	if i < 0 {
		return plan{}, notFoundIn("custom dimension", in.ID, "list_custom_dimensions")
	}
	old := dims[i]
	if in.Active == nil {
		after.Active = old.Active
	}
	patch := api.CustomDimensionPatch{Name: &in.Name, Key: &in.Key, Scope: &in.Scope, Description: &in.Description, Active: in.Active}
	return plan{tier: T1, orgID: s.OrgID, summary: "Change the custom dimension “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "update", Object: "custom_dimension", Label: old.Name, SiteID: s.ID,
			Fields: fieldsOf(dimensionDiff{Name: old.Name, Key: old.Key, Scope: old.Scope, Description: old.Description, Active: old.Active}, after)},
			Requests: []approval.Request{{Method: http.MethodPatch, Path: base + "/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

// SetSiteSearchInput is the argument of set_site_search.
type SetSiteSearchInput struct {
	SiteID uint32   `json:"site_id" jsonschema:"The website (site_id from list_sites)."`
	Params []string `json:"params" jsonschema:"The complete list of query parameter names (case-insensitive, at most 20), e.g. [\"q\",\"s\"]; empty: no site search from URLs."`
	WriteOptions
}

func planSiteSearch(t tools, ctx context.Context, p authz.Principal, in SetSiteSearchInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	var cur api.SiteSearch
	if err := t.get(ctx, p, siteBase(s)+"/site-search", &cur); err != nil {
		return plan{}, err
	}
	params := in.Params
	if params == nil {
		params = []string{}
	}
	type search struct {
		Params []string `json:"params"`
	}
	return plan{tier: T1, orgID: s.OrgID, summary: "Set the site search parameters of " + s.Name + " to " + strings.Join(params, ", "),
		change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "update", Object: "site_search", Label: s.Name, SiteID: s.ID,
			Fields: fieldsOf(search{cur.Params}, search{params})}, Requests: []approval.Request{{Method: http.MethodPut,
			Path: siteBase(s) + "/site-search", Body: jsonBody(search{params})}}},
	}, nil
}

// UpdateSiteInput is the argument of update_site: the fields of a site an MCP client may change (concept §7).
type UpdateSiteInput struct {
	SiteID              uint32    `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Name                string    `json:"name,omitempty" jsonschema:"New display name; omit to keep it."`
	Domain              string    `json:"domain,omitempty" jsonschema:"New host name (websites) or app id (apps); omit to keep it."`
	Timezone            string    `json:"timezone,omitempty" jsonschema:"New IANA time zone of the reports (applies to past days too); omit to keep it."`
	Currency            string    `json:"currency,omitempty" jsonschema:"New ISO 4217 currency of revenue values; omit to keep it."`
	ExcludedQueryParams *[]string `json:"excluded_query_params,omitempty" jsonschema:"The complete list of query parameters removed from page URLs and referrers before storage (privacy settings); it may only add parameters. Omit to keep it."`
	WriteOptions
}

type siteDiff struct {
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Timezone string `json:"timezone"`
	Currency string `json:"currency"`
}

func planUpdateSite(t tools, ctx context.Context, p authz.Principal, in UpdateSiteInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	domain := in.Domain
	norm := sites.NormalizeDomain
	if s.Kind == sites.KindApp {
		norm = sites.NormalizeAppID
	}
	if n, err := norm(domain); domain != "" && err == nil { // as the API stores it: another spelling is no change
		domain = n
	}
	before := siteDiff{Name: s.Name, Domain: s.Domain, Timezone: s.Timezone, Currency: s.Currency}
	after := siteDiff{Name: cmp.Or(in.Name, s.Name), Domain: cmp.Or(domain, s.Domain), Timezone: cmp.Or(in.Timezone, s.Timezone),
		Currency: cmp.Or(in.Currency, s.Currency)}
	pl := plan{tier: T1, orgID: s.OrgID, summary: "Change the settings of " + s.Name,
		change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "update", Object: "site", Label: s.Name, SiteID: s.ID,
			Fields: fieldsOf(before, after)}}}
	// Changes of data collection are T2 (concept §3 principle 4, §12): the domain (an app's app id) decides which events
	// are accepted (collector/hosts.go), and a currency without an ECB rate on either side rejects amounts sent in
	// another one (collector/currency.go). Name, time zone and the other settings only change reports.
	if after.Domain != before.Domain || after.Currency != before.Currency && !(fx.Supported(before.Currency) && fx.Supported(after.Currency)) {
		pl.tier, pl.summary = T2, pl.summary+" (changes which events are accepted)"
	}
	if after != before {
		patch := api.SitePatch{}
		if in.Name != "" {
			patch.Name = &in.Name
		}
		if in.Domain != "" {
			patch.Domain = &in.Domain
		}
		if in.Timezone != "" {
			patch.Timezone = &in.Timezone
		}
		if in.Currency != "" {
			patch.Currency = &in.Currency
		}
		pl.change.Requests = append(pl.change.Requests, approval.Request{Method: http.MethodPatch, Path: siteBase(s), Body: jsonBody(patch)})
	}
	if in.ExcludedQueryParams != nil {
		if t.o.State == nil {
			return plan{}, errors.New("privacy settings are not available")
		}
		pr, err := t.o.State.GetPrivacy(ctx, s.OrgID, s.ID)
		if err != nil {
			slog.ErrorContext(ctx, "get privacy", "err", err)
			return plan{}, unavailable("could not read the privacy settings")
		}
		same := func(a string) func(string) bool {
			return func(b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
		}
		for _, old := range pr.ExcludedQueryParams { // loosening privacy is UI only (concept §9: T3)
			if !slices.ContainsFunc(*in.ExcludedQueryParams, same(old)) {
				return plan{}, deniedError("removing the excluded query parameter " + old + " loosens privacy: only a person can do that, at " +
					t.settingsURL("privacy", s.ID))
			}
		}
		// The list sent is the current one plus the added parameters, never fewer (an approval re-plans it when a
		// person approves: approvals.go).
		params := slices.Clone(pr.ExcludedQueryParams)
		for _, n := range *in.ExcludedQueryParams {
			if !slices.ContainsFunc(params, same(n)) {
				params = append(params, n)
			}
		}
		if len(params) != len(pr.ExcludedQueryParams) {
			pl.change.Diff.Fields = append(pl.change.Diff.Fields, approval.Field{Field: "excluded_query_params",
				Before: pr.ExcludedQueryParams, After: params})
			pl.change.Requests = append(pl.change.Requests, approval.Request{Method: http.MethodPatch, Path: siteBase(s) + "/privacy",
				Body: jsonBody(api.PrivacyPatch{ExcludedQueryParams: &params})})
		}
	}
	if len(pl.change.Requests) == 0 {
		return plan{}, errors.New("nothing to change: pass at least one field that differs from the current settings (get_site_state)")
	}
	return pl, nil
}

// ---- Publishable keys

// CreateKeyInput is the argument of create_publishable_key.
type CreateKeyInput struct {
	SiteID         uint32   `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Name           string   `json:"name" jsonschema:"Display name, e.g. Website snippet or iOS app (1-100 characters)."`
	AllowedOrigins []string `json:"allowed_origins,omitempty" jsonschema:"Origins browsers may send events with this key from, e.g. https://www.example.com (at most 20); empty: any."`
	WriteOptions
}

func planCreateKey(t tools, ctx context.Context, p authz.Principal, in CreateKeyInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	type key struct {
		Name           string   `json:"name"`
		AllowedOrigins []string `json:"allowed_origins,omitempty"`
	}
	body := key{Name: in.Name, AllowedOrigins: in.AllowedOrigins}
	return plan{tier: T1, orgID: s.OrgID, summary: "Create the publishable key “" + in.Name + "” for " + s.Name,
		change: approval.Change{Perm: authz.SitesManage, Diff: approval.Diff{Action: "create", Object: "publishable_key", Label: in.Name, SiteID: s.ID,
			Fields: fieldsOf(nil, body)}, Requests: []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/keys", Body: jsonBody(body)}}},
	}, nil
}

func planRevokeKey(t tools, ctx context.Context, p authz.Principal, in DeleteSiteObjectInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.SitesManage, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if t.o.State == nil {
		return plan{}, errors.New("publishable keys are not available")
	}
	keys, err := t.o.State.ListSiteKeys(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "list site keys", "err", err)
		return plan{}, unavailable("could not read the publishable keys")
	}
	i := slices.IndexFunc(keys, func(k sites.Key) bool { return k.ID == in.ID && k.RevokedAt == nil })
	if i < 0 {
		return plan{}, notFoundIn("active publishable key", in.ID, "get_site_state")
	}
	k := keys[i]
	type key struct {
		Name           string   `json:"name"`
		Last4          string   `json:"last4"`
		AllowedOrigins []string `json:"allowed_origins,omitempty"`
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Revoke the publishable key “" + k.Name + "” (…" + k.Last4 + ") of " + s.Name,
		change: approval.Change{Perm: authz.SitesManage, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "publishable_key",
			Label: k.Name, SiteID: s.ID, Fields: removed(key{k.Name, k.Last4, k.AllowedOrigins})},
			Requests: []approval.Request{{Method: http.MethodDelete, Path: siteBase(s) + "/keys/" + strconv.FormatInt(k.ID, 10)}}},
	}, nil
}

// ---- Error triage

func planErrorState(t tools, ctx context.Context, p authz.Principal, in ErrorStateInput) (plan, error) {
	if t.o.Exception == nil { // a server that plans approvals without error groups (Replanner)
		return plan{}, errors.New("error groups are not available")
	}
	list, err := t.sitesOf(ctx, p, api.ErrorStatePermission, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	type state struct {
		State             string     `json:"state"`
		ResolvedInRelease string     `json:"resolved_in_release,omitempty"`
		IgnoredUntil      *time.Time `json:"ignored_until,omitempty"`
		IgnoreCount       int        `json:"ignore_count,omitempty"`
		Note              string     `json:"note,omitempty"`
	}
	body := state{State: in.State, ResolvedInRelease: strings.TrimSpace(in.ResolvedInRelease), IgnoreCount: in.IgnoreCount,
		Note: strings.TrimSpace(in.Note)}
	if in.IgnoredUntil != "" {
		until, err := time.Parse(time.RFC3339, in.IgnoredUntil)
		if err != nil {
			return plan{}, errors.New("ignored_until must be an RFC 3339 time")
		}
		body.IgnoredUntil = &until
	}
	g, err := t.o.Exception(ctx, s.OrgID, s.ID, in.Fingerprint) // the group exists, and its state for the diff
	if err != nil {
		return plan{}, groupsError(ctx, err, "reading the exception group")
	}
	before := state{State: g.State, ResolvedInRelease: g.ResolvedInRelease}
	return plan{tier: T0, orgID: s.OrgID, summary: "Set the error group " + in.Fingerprint + " on " + s.Name + " to " + in.State,
		change: approval.Change{Perm: api.ErrorStatePermission, Diff: approval.Diff{Action: "update", Object: "error_group", Label: in.Fingerprint,
			SiteID: s.ID, Fields: fieldsOf(before, body)}, Requests: []approval.Request{{Method: http.MethodPut,
			Path: siteBase(s) + "/error-groups/" + url.PathEscape(in.Fingerprint) + "/state", Body: jsonBody(body)}}},
	}, nil
}

// ---- apply_config_plan

// PlanStep is one tool call of apply_config_plan.
type PlanStep struct {
	Tool      string         `json:"tool" jsonschema:"A configuration or tracking change: save_goal, delete_goal, save_segment, delete_segment, save_dashboard, delete_dashboard, save_report, delete_report, save_funnel, delete_funnel, save_calculated_metric, delete_calculated_metric, save_custom_dimension, set_site_search, update_site, create_site, create_publishable_key, revoke_publishable_key, update_privacy, update_tracking_config, delete_site, save_alert, delete_alert, save_scheduled_report, delete_scheduled_report, save_webhook, delete_webhook or send_test_notification."`
	Arguments map[string]any `json:"arguments" jsonschema:"Its arguments, as you would call it (without dry_run, client_ref and confirm_token)."`
}

// ApplyConfigPlanInput is the argument of apply_config_plan.
type ApplyConfigPlanInput struct {
	Plan []PlanStep `json:"plan" jsonschema:"1-20 changes, run in this order."`
	WriteOptions
}

// planTool reports whether tool s may be a step of apply_config_plan: a write tool of the config or tracking toolset,
// not one that runs only on its own (request_ingest_token).
func planTool(s *ToolSpec) bool {
	return s != nil && s.bind.plan != nil && s.Name != "apply_config_plan" && !s.single && (s.Toolset == ToolsetConfig || s.Toolset == ToolsetTracking)
}

func planConfig(t tools, ctx context.Context, p authz.Principal, in ApplyConfigPlanInput) (plan, error) {
	if len(in.Plan) == 0 || len(in.Plan) > approval.MaxChanges {
		return plan{}, fmt.Errorf("plan takes 1-%d changes", approval.MaxChanges)
	}
	pl := plan{orgID: p.OrgID}
	var summaries []string
	for i, st := range in.Plan {
		s := specs[st.Tool]
		if !planTool(s) || (s.Offered != nil && !s.Offered(t.o)) {
			return plan{}, fmt.Errorf("plan[%d]: %q is not a configuration or tracking change (see the tool description)", i, st.Tool)
		}
		if err := offered(p, s); err != nil { // the change as if called now: toolsets, classes, write mode
			return plan{}, fmt.Errorf("plan[%d]: %w", i, err)
		}
		raw, _ := json.Marshal(st.Arguments)
		item, err := s.bind.plan(t, ctx, p, raw)
		if err != nil {
			return plan{}, fmt.Errorf("plan[%d] (%s): %w", i, st.Tool, err)
		}
		if item.orgID != p.OrgID {
			return plan{}, fmt.Errorf("plan[%d]: not in this organization", i)
		}
		c := item.change
		c.Tool, c.Args = s.Name, callArgs(raw)
		pl.batch = append(pl.batch, c)
		pl.tier = max(pl.tier, item.tier)
		summaries = append(summaries, item.summary)
	}
	pl.summary = fmt.Sprintf("Apply %d changes: %s", len(summaries), strings.Join(summaries, "; "))
	return pl, nil
}
