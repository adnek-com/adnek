package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Saved Explorer reports, annotations, insights and groups.

// ReportStore stores saved reports, annotations and groups. Errors are sites.ErrReportNotFound,
// sites.ErrInvalidReport, sites.ErrAnnotationNotFound, sites.ErrInvalidAnnotation and sites.ErrInvalidGroup.
type ReportStore interface {
	ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error)
	GetCustomReport(ctx context.Context, orgID uint32, id int64) (sites.CustomReport, error)
	CreateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error)
	UpdateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error)
	DeleteCustomReport(ctx context.Context, orgID uint32, id int64) error
	ListAnnotations(ctx context.Context, orgID uint32, siteIDs []uint32, from, to string, o sites.Owner) ([]sites.Annotation, error)
	GetAnnotation(ctx context.Context, orgID uint32, id int64) (sites.Annotation, error)
	CreateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error)
	UpdateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error)
	DeleteAnnotation(ctx context.Context, orgID uint32, id int64) error
	GroupReader
	CreateGroup(ctx context.Context, s sites.Site, memberIDs []uint32) (uint32, error)
	UpdateGroup(ctx context.Context, s sites.Site, memberIDs []uint32) error
}

// GroupReader resolves groups to their member sites: Groups for an org, GroupsByIDs for the groups among ids (the
// automatic group "All websites and apps" with every website and app of its org).
type GroupReader interface {
	Groups(ctx context.Context, orgID uint32) (map[uint32][]uint32, error)
	GroupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error)
}

// ErrGroupMemberDenied: the caller may read a group but not every one of its websites and apps.
var ErrGroupMemberDenied = errors.New("this group includes websites or apps you cannot read; ask an admin for access to all of them")

// ExpandGroups replaces the groups in list by their member sites (deduplicated, in order) and reports whether it
// expanded any. check authorizes each member; a group with any member the caller may not read is ErrGroupMemberDenied
// (never a silently partial number).
func ExpandGroups(ctx context.Context, groups GroupReader, store interface {
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error)
}, list []sites.Site, check func(sites.Site) bool) ([]sites.Site, bool, error) {
	if groups == nil || len(list) == 0 {
		return list, false, nil
	}
	ids := make([]uint32, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	byGroup, err := groups.GroupsByIDs(ctx, ids)
	if err != nil || len(byGroup) == 0 {
		return list, false, err
	}
	out := make([]sites.Site, 0, len(list))
	seen := map[uint32]bool{}
	add := func(s sites.Site) {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	for _, s := range list {
		memberIDs, isGroup := byGroup[s.ID]
		if !isGroup {
			add(s)
			continue
		}
		members, err := store.SitesByIDs(ctx, memberIDs)
		if err != nil {
			return nil, false, err
		}
		if len(members) == 0 {
			return nil, false, ErrGroupMemberDenied
		}
		for _, m := range members {
			if m.OrgID != s.OrgID || !check(m) {
				return nil, false, ErrGroupMemberDenied
			}
			add(m)
		}
	}
	return out, true, nil
}

// withGroups marks the groups among list (sites of orgID) and drops those the caller cannot read every member of.
func (h *handlers) withGroups(ctx context.Context, p authz.Principal, orgID uint32, list []sites.Site) []sites.Site {
	return withGroups(ctx, h.o.CustomReports, h.o.Sites, p, orgID, list)
}

func withGroups(ctx context.Context, groups GroupReader, store SiteLister, p authz.Principal, orgID uint32, list []sites.Site) []sites.Site {
	if groups == nil {
		return list
	}
	return MarkGroups(ctx, groups, store, orgID, list, func(s sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
	})
}

// SiteLister lists an org's sites.
type SiteLister interface {
	ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error)
}

// ReadableSites is the site list rule REST (listSites) and MCP (list_sites) share: the sites of orgID that p may read,
// with the groups marked (their members) and dropped unless p may read every member; groups nil: no group marks.
func ReadableSites(ctx context.Context, store SiteLister, groups GroupReader, p authz.Principal, orgID uint32) ([]sites.Site, error) {
	list, err := store.ListSitesByOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var readable []sites.Site // a new slice: the store's may be shared
	for _, s := range list {
		if authz.Decide(p, authz.SitesRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
			readable = append(readable, s)
		}
	}
	return withGroups(ctx, groups, store, p, orgID, readable), nil
}

// MarkGroups sets SiteIDs (and kind group) on the groups among list (sites of orgID) and drops the groups with a
// member readable reports false for. Lookup errors leave list unmarked.
func MarkGroups(ctx context.Context, groups GroupReader, store interface {
	ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error)
}, orgID uint32, list []sites.Site, readable func(sites.Site) bool) []sites.Site {
	if len(list) == 0 {
		return list
	}
	byGroup, err := groups.Groups(ctx, orgID)
	if err != nil {
		slog.WarnContext(ctx, "list groups", "err", err)
		return list
	}
	if len(byGroup) == 0 {
		return list
	}
	all, err := store.ListSitesByOrg(ctx, orgID)
	if err != nil {
		return list
	}
	ok := map[uint32]bool{}
	for _, s := range all {
		ok[s.ID] = readable(s)
	}
	out := make([]sites.Site, 0, len(list))
	for _, s := range list {
		if m, isGroup := byGroup[s.ID]; isGroup {
			// The automatic group only once it groups something (two websites or apps), like any group.
			if len(m) == 0 || s.All && len(m) < sites.MinGroupSites || slices.ContainsFunc(m, func(id uint32) bool { return !ok[id] }) {
				continue
			}
			s.Kind, s.SiteIDs = sites.KindGroup, &m
		}
		out = append(out, s)
	}
	return out
}

// groupActivity is the earliest first and the latest last event of the members; nil without any.
func groupActivity(act map[uint32]sites.Activity, members []uint32) (first, last *time.Time) {
	for _, id := range members {
		a, ok := act[id]
		if !ok {
			continue
		}
		if first == nil || a.FirstEventAt.Before(*first) {
			first = &a.FirstEventAt
		}
		if last == nil || a.LastEventAt.After(*last) {
			last = &a.LastEventAt
		}
	}
	return first, last
}

// CustomReport is a saved report with what the caller may do with it.
type CustomReport struct {
	sites.CustomReport
	Mine     bool `json:"mine" doc:"You created the report."`
	Editable bool `json:"editable" doc:"You may change or delete it: your own private report, or a shared one with dashboards:write."`
}

// CustomReportFields are the fields of a new saved report.
type CustomReportFields struct {
	SiteID      uint32                 `json:"site_id" doc:"The site (or group) the report belongs to."`
	Name        string                 `json:"name" minLength:"1" maxLength:"100"`
	Description string                 `json:"description,omitempty" maxLength:"500"`
	Definition  sites.ReportDefinition `json:"definition"`
	Visibility  string                 `json:"visibility" enum:"private,org" doc:"private: only you; org: everyone who can read the site (needs dashboards:write)."`
}

// CustomReportPatch changes some fields of a saved report; omitted fields stay as they are.
type CustomReportPatch struct {
	Name        *string                 `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Description *string                 `json:"description,omitempty" maxLength:"500"`
	Definition  *sites.ReportDefinition `json:"definition,omitempty"`
	Visibility  *string                 `json:"visibility,omitempty" enum:"private,org" doc:"Share (org) or unshare (private); needs dashboards:write."`
}

// CustomReportsOutput is the response of listCustomReports.
type CustomReportsOutput struct {
	Body struct {
		Reports []CustomReport `json:"reports" nullable:"false"`
	}
}

// CustomReportOutput is the response of createCustomReport and updateCustomReport.
type CustomReportOutput struct{ Body CustomReport }

// CustomReportInput addresses one saved report.
type CustomReportInput struct {
	ID int64 `path:"id" doc:"Report id"`
}

// Annotation is an annotation with what the caller may do with it.
type Annotation struct {
	sites.Annotation
	Mine     bool `json:"mine" doc:"You created the annotation."`
	Editable bool `json:"editable" doc:"You may change or delete it: your own private one, or a shared one with annotations:write."`
}

// AnnotationFields are the fields of a new annotation.
type AnnotationFields struct {
	SiteID     uint32 `json:"site_id" doc:"The site (or group) the note belongs to."`
	Day        string `json:"day" format:"date" doc:"YYYY-MM-DD in the site time zone, e.g. the day of a deploy."`
	EndDay     string `json:"end_day,omitempty" doc:"Last day (inclusive) for a range, e.g. a campaign; omit for one day."`
	Note       string `json:"note" minLength:"1" maxLength:"500"`
	Visibility string `json:"visibility,omitempty" enum:"private,org" default:"org" doc:"org (default): everyone who can read the site, needs annotations:write; private: only you."`
}

// AnnotationPatch changes some fields of an annotation; omitted fields stay as they are.
type AnnotationPatch struct {
	Day        *string `json:"day,omitempty"`
	EndDay     *string `json:"end_day,omitempty" doc:"Empty string: a single day."`
	Note       *string `json:"note,omitempty" minLength:"1" maxLength:"500"`
	Visibility *string `json:"visibility,omitempty" enum:"private,org"`
}

// AnnotationsInput is the request of listAnnotations.
type AnnotationsInput struct {
	SiteID uint32 `query:"site_id" required:"true" doc:"The website, app or group (site id); for a group also the notes of its websites and apps."`
	From   string `query:"from" required:"true" doc:"First day, YYYY-MM-DD."`
	To     string `query:"to" required:"true" doc:"Last day, YYYY-MM-DD."`
}

// AnnotationsOutput is the response of listAnnotations.
type AnnotationsOutput struct {
	Body struct {
		Annotations []Annotation `json:"annotations" nullable:"false"`
	}
}

// AnnotationOutput is the response of createAnnotation and updateAnnotation.
type AnnotationOutput struct{ Body Annotation }

// AnnotationInput addresses one annotation.
type AnnotationInput struct {
	ID int64 `path:"id" doc:"Annotation id"`
}

// InsightsInput is the request of getInsights.
type InsightsInput struct {
	SiteInput
	Body semantic.InsightsQuery
}

// InsightsOutput is the response of getInsights.
type InsightsOutput struct{ Body *semantic.Insights }

const (
	customReportsDescription = "Saved Explorer reports: a named query definition (metrics, dimensions, interval, filter, chart) of a " +
		"site, computed at query time. Private reports are visible to their creator only; shared (org) reports to everyone " +
		"who can read the site and are changed with dashboards:write. Another user's private report answers 404."
	annotationsDescription = "Annotations are dated notes on a site's charts (a deploy, a campaign, an outage). Shared (org) notes " +
		"are visible to everyone who can read the site and need annotations:write to create or change; private notes need only " +
		"stats:read. Changes are audited."
	groupsDescription = "A group (kind group) reports on several websites and apps of one organization (site_id IN (...)); " +
		"every report, saved report and annotation works on it. It is never tracked. Reading it needs stats:read on the group and " +
		"on every member (else 403, never a partial number); visitor-level data is not available on groups. Day boundaries use " +
		"the group's time zone for all members; revenue sums only across members with the same currency."
)

func registerExplore(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.CustomReports == nil {
			return huma.Error503ServiceUnavailable("saved reports, annotations and groups are not available")
		}
		return nil
	}

	// ---- Saved reports

	huma.Register(api, op(huma.Operation{
		OperationID: "listCustomReports", Method: http.MethodGet, Path: "/api/v1/custom-reports",
		Summary: "List the saved reports of a site", Description: "Shared reports and your private ones, by name. " + customReportsDescription,
		Tags: []string{"reports"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SegmentsInput) (*CustomReportsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.SiteID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		list, err := o.CustomReports.ListCustomReports(ctx, s.OrgID, s.ID, SegmentOwner(p))
		if err != nil {
			return nil, reportError(ctx, err)
		}
		out := &CustomReportsOutput{}
		out.Body.Reports = make([]CustomReport, len(list))
		for i, r := range list {
			out.Body.Reports[i] = reportView(p, r, s)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createCustomReport", Method: http.MethodPost, Path: "/api/v1/custom-reports", DefaultStatus: http.StatusCreated,
		Summary: "Save a report", Description: customReportsDescription, Tags: []string{"reports"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *struct{ Body CustomReportFields }) (*CustomReportOutput, error) {
		b := in.Body
		p, s, err := h.site(ctx, authz.StatsRead, b.SiteID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		r := sites.CustomReport{OrgID: s.OrgID, SiteID: s.ID, Name: b.Name, Description: b.Description, Definition: b.Definition,
			Visibility: b.Visibility, Owner: SegmentOwner(p)}
		if err := h.checkOwned(ctx, p, r.Visibility, r.Owner, authz.DashboardsWrite, s); err != nil {
			return nil, err
		}
		if err := h.checkDefinition(r.Definition); err != nil {
			return nil, err
		}
		if r, err = o.CustomReports.CreateCustomReport(ctx, r); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "custom_report.created", TargetType: "custom_report",
			TargetID: itoa(r.ID), Details: map[string]any{"name": r.Name, "visibility": r.Visibility}})
		return &CustomReportOutput{Body: reportView(p, r, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateCustomReport", Method: http.MethodPatch, Path: "/api/v1/custom-reports/{id}",
		Summary: "Rename, change, share or unshare a saved report", Description: "Omitted fields stay as they are. " + customReportsDescription,
		Tags: []string{"reports"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *struct {
		CustomReportInput
		Body CustomReportPatch
	}) (*CustomReportOutput, error) {
		p, r, s, err := h.editableReport(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		set(&r.Name, b.Name)
		set(&r.Description, b.Description)
		set(&r.Definition, b.Definition)
		if b.Visibility != nil && *b.Visibility != r.Visibility {
			r.Visibility = *b.Visibility
			if _, err := h.require(ctx, authz.DashboardsWrite, siteResource(s)); err != nil {
				return nil, err
			}
		}
		if err := h.checkDefinition(r.Definition); err != nil {
			return nil, err
		}
		if r, err = o.CustomReports.UpdateCustomReport(ctx, r); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "custom_report.updated", TargetType: "custom_report",
			TargetID: itoa(r.ID), Details: map[string]any{"name": r.Name, "visibility": r.Visibility}})
		return &CustomReportOutput{Body: reportView(p, r, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteCustomReport", Method: http.MethodDelete, Path: "/api/v1/custom-reports/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a saved report", Description: customReportsDescription, Tags: []string{"reports"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *CustomReportInput) (*struct{}, error) {
		_, r, s, err := h.editableReport(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.CustomReports.DeleteCustomReport(ctx, r.OrgID, r.ID); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "custom_report.deleted", TargetType: "custom_report",
			TargetID: itoa(r.ID), Details: map[string]any{"name": r.Name}})
		return nil, nil
	})

	// ---- Annotations

	huma.Register(api, op(huma.Operation{
		OperationID: "listAnnotations", Method: http.MethodGet, Path: "/api/v1/annotations",
		Summary: "List the annotations of a site in a period", Description: "Notes overlapping from-to, oldest first (max 500). " + annotationsDescription,
		Tags: []string{"annotations"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *AnnotationsInput) (*AnnotationsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.SiteID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		ids := []uint32{s.ID}
		if m, err := o.CustomReports.GroupsByIDs(ctx, ids); err == nil && len(m[s.ID]) > 0 { // a group also shows its members' notes
			if ms, err := o.Sites.SitesByIDs(ctx, m[s.ID]); err == nil {
				for _, member := range ms {
					if authz.Decide(p, authz.StatsRead, siteResource(member)).Allowed() {
						ids = append(ids, member.ID)
					}
				}
			}
		}
		list, err := o.CustomReports.ListAnnotations(ctx, s.OrgID, ids, in.From, in.To, SegmentOwner(p))
		if err != nil {
			return nil, reportError(ctx, err)
		}
		out := &AnnotationsOutput{}
		out.Body.Annotations = make([]Annotation, len(list))
		for i, a := range list {
			out.Body.Annotations[i] = annotationView(p, a, s)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createAnnotation", Method: http.MethodPost, Path: "/api/v1/annotations", DefaultStatus: http.StatusCreated,
		Summary: "Annotate a day or a range", Description: annotationsDescription, Tags: []string{"annotations"},
	}, string(authz.AnnotationsWrite), false), func(ctx context.Context, in *struct{ Body AnnotationFields }) (*AnnotationOutput, error) {
		a, err := h.CreateAnnotation(ctx, in.Body)
		if err != nil {
			return nil, err
		}
		return &AnnotationOutput{Body: a}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateAnnotation", Method: http.MethodPatch, Path: "/api/v1/annotations/{id}",
		Summary: "Change an annotation", Description: "Omitted fields stay as they are. " + annotationsDescription,
		Tags: []string{"annotations"},
	}, string(authz.AnnotationsWrite), false), func(ctx context.Context, in *struct {
		AnnotationInput
		Body AnnotationPatch
	}) (*AnnotationOutput, error) {
		p, a, s, err := h.editableAnnotation(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		set(&a.Day, b.Day)
		set(&a.EndDay, b.EndDay)
		set(&a.Note, b.Note)
		if b.Visibility != nil && *b.Visibility != a.Visibility {
			a.Visibility = *b.Visibility
			if _, err := h.require(ctx, authz.AnnotationsWrite, siteResource(s)); err != nil {
				return nil, err
			}
		}
		if a, err = o.CustomReports.UpdateAnnotation(ctx, a); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "annotation.updated", TargetType: "annotation",
			TargetID: itoa(a.ID), Details: map[string]any{"day": a.Day, "visibility": a.Visibility}})
		return &AnnotationOutput{Body: annotationView(p, a, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteAnnotation", Method: http.MethodDelete, Path: "/api/v1/annotations/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete an annotation", Description: annotationsDescription, Tags: []string{"annotations"},
	}, string(authz.AnnotationsWrite), false), func(ctx context.Context, in *AnnotationInput) (*struct{}, error) {
		_, a, s, err := h.editableAnnotation(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.CustomReports.DeleteAnnotation(ctx, a.OrgID, a.ID); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "annotation.deleted", TargetType: "annotation",
			TargetID: itoa(a.ID), Details: map[string]any{"day": a.Day}})
		return nil, nil
	})

	// ---- Insights

	huma.Register(api, op(huma.Operation{
		OperationID: "getInsights", Method: http.MethodPost, Path: "/api/v1/sites/{id}/insights",
		Summary: "Movers and shakers: what changed between two periods",
		Description: "For one additive metric, the period total against the comparison period and per dimension the values with the " +
			"biggest absolute rises and falls and the biggest relative changes, ignoring values below a volume floor (noise). " +
			"Two semantic queries per dimension; aggregates only.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *InsightsInput) (*InsightsOutput, error) {
		scope, err := h.querySites(ctx, []uint32{in.ID})
		if err != nil {
			return nil, err
		}
		scope.VisitorLevel = false
		q := in.Body
		q.SiteIDs = scope.SiteIDs
		res, err := o.Catalog.RunInsights(ctx, o.Engine.Run, scope, q)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		return &InsightsOutput{Body: res}, nil
	})
}

// createGroup is createSite for kind group: needs stats:read on every member (sites:create was checked).
func (h *handlers) createGroup(ctx context.Context, p authz.Principal, orgID uint32, b SiteCreate) (*CreatedSiteOutput, error) {
	if h.o.CustomReports == nil {
		return nil, huma.Error503ServiceUnavailable("groups are not available")
	}
	if b.Domain != "" || b.TrackingHost != "" || b.Preset != "" {
		return nil, huma.Error422UnprocessableEntity("a group takes no domain, tracking_host or preset")
	}
	s := sites.Site{OrgID: orgID, Kind: sites.KindGroup, Name: strings.TrimSpace(b.Name), Timezone: b.Timezone, Currency: b.Currency}
	err := s.ApplyPreset("")
	if err == nil && b.Features != nil {
		err = s.SetFeatures(b.Features)
	}
	if err != nil {
		return nil, siteWriteError(ctx, err)
	}
	if err := h.checkGroup(ctx, p, &s, b.SiteIDs); err != nil {
		return nil, err
	}
	id, err := h.o.CustomReports.CreateGroup(ctx, s, b.SiteIDs)
	if err != nil {
		return nil, reportError(ctx, err)
	}
	h.audit(ctx, audit.Event{OrgID: orgID, SiteID: id, Action: "site.created", TargetType: "site", TargetID: fmt.Sprint(id),
		Details: map[string]any{"name": s.Name, "kind": sites.KindGroup, "site_ids": b.SiteIDs}})
	out, err := h.groupOutput(ctx, p, id)
	if err != nil {
		return nil, err
	}
	return &CreatedSiteOutput{Body: CreatedSite{Site: out.Body, SnippetKind: sites.SnippetHTML}}, nil
}

// updateGroup is updateSite for a group s: name, time zone, currency, features and members; stats:read on every member.
// The automatic group (all) keeps its name and members.
func (h *handlers) updateGroup(ctx context.Context, p authz.Principal, s sites.Site, b SitePatch) (*SiteOutput, error) {
	if h.o.CustomReports == nil {
		return nil, huma.Error503ServiceUnavailable("groups are not available")
	}
	if b.Domain != nil || b.TrackingHost != nil || b.TrackingHostStrict != nil || b.VisitorLogEnabled != nil || b.CrossSite != nil || b.HeatmapSample != nil {
		return nil, huma.Error422UnprocessableEntity("a group takes only name, timezone, currency, features and site_ids")
	}
	if s.All && (b.Name != nil || b.SiteIDs != nil) {
		return nil, huma.Error422UnprocessableEntity("the automatic group of all websites and apps keeps its name and members; it takes timezone, currency and features")
	}
	current, err := h.o.CustomReports.GroupsByIDs(ctx, []uint32{s.ID})
	if err != nil {
		return nil, reportError(ctx, err)
	}
	members := current[s.ID]
	set(&s.Name, b.Name)
	set(&s.Timezone, b.Timezone)
	set(&s.Currency, b.Currency)
	set(&members, b.SiteIDs)
	s.Name = strings.TrimSpace(s.Name)
	beforeFeatures := s.FeatureList()
	if b.Features != nil {
		if err := s.SetFeatures(*b.Features); err != nil {
			return nil, siteWriteError(ctx, err)
		}
	}
	if err := h.checkGroup(ctx, p, &s, members); err != nil {
		return nil, err
	}
	if err := h.o.CustomReports.UpdateGroup(ctx, s, members); err != nil {
		return nil, reportError(ctx, err)
	}
	h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.updated", TargetType: "site", TargetID: fmt.Sprint(s.ID),
		Details: map[string]any{"name": s.Name, "timezone": s.Timezone, "currency": s.Currency, "site_ids": members,
			"features": map[string][]string{"from": beforeFeatures, "to": s.FeatureList()}}})
	return h.groupOutput(ctx, p, s.ID)
}

// CreateAnnotation authorizes and stores a new annotation for the request's principal (REST and MCP).
func (h *handlers) CreateAnnotation(ctx context.Context, b AnnotationFields) (Annotation, error) {
	p, s, err := h.site(ctx, authz.StatsRead, b.SiteID)
	if err == nil && h.o.CustomReports == nil {
		err = huma.Error503ServiceUnavailable("annotations are not available")
	}
	if err != nil {
		return Annotation{}, err
	}
	if b.Visibility == "" {
		b.Visibility = sites.SegmentOrg
	}
	a := sites.Annotation{OrgID: s.OrgID, SiteID: s.ID, Day: b.Day, EndDay: b.EndDay, Note: b.Note, Visibility: b.Visibility, Owner: SegmentOwner(p)}
	if err := h.checkOwned(ctx, p, a.Visibility, a.Owner, authz.AnnotationsWrite, s); err != nil {
		return Annotation{}, err
	}
	if a, err = h.o.CustomReports.CreateAnnotation(ctx, a); err != nil {
		return Annotation{}, reportError(ctx, err)
	}
	h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "annotation.created", TargetType: "annotation",
		TargetID: itoa(a.ID), Details: map[string]any{"day": a.Day, "visibility": a.Visibility}})
	return annotationView(p, a, s), nil
}

func siteResource(s sites.Site) authz.Resource { return authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled) }

// checkOwned authorizes a new item's visibility: shared items need perm on the site; private ones an owner.
func (h *handlers) checkOwned(ctx context.Context, p authz.Principal, visibility string, owner sites.Owner, perm authz.Permission, s sites.Site) error {
	if visibility == sites.SegmentPrivate {
		if owner == (sites.Owner{}) {
			return problem(http.StatusForbidden, authz.ReasonRole, "this credential has no user or service account to own a private item")
		}
		return nil
	}
	_, err := h.require(ctx, perm, siteResource(s))
	return err
}

func reportView(p authz.Principal, r sites.CustomReport, s sites.Site) CustomReport {
	mine := r.OwnedBy(SegmentOwner(p))
	return CustomReport{CustomReport: r, Mine: mine, Editable: ownedEditable(p, mine, r.Visibility, authz.DashboardsWrite, siteResource(s))}
}

func annotationView(p authz.Principal, a sites.Annotation, s sites.Site) Annotation {
	mine := a.OwnedBy(SegmentOwner(p))
	// On a group, a member's note is checked on the member.
	r := authz.Site(s.OrgID, a.SiteID, s.VisitorLogEnabled)
	return Annotation{Annotation: a, Mine: mine, Editable: ownedEditable(p, mine, a.Visibility, authz.AnnotationsWrite, r)}
}

// visibleOwned authorizes reading an owned item (dashboard, segment, saved report, annotation) of orgID on siteID
// (nil: every site of the org): other users' private items, unknown sites, sites of another org and sites the
// caller cannot read are the same 404 (a 403 would confirm the item exists). Every owned item type goes through it.
func (h *handlers) visibleOwned(ctx context.Context, what string, orgID uint32, siteID *uint32, visibility string, owner sites.Owner) (authz.Principal, sites.Site, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, sites.Site{}, err
	}
	notFound := errNotFound(what)
	if visibility == sites.SegmentPrivate && !(sites.CustomReport{Owner: owner}).OwnedBy(SegmentOwner(p)) {
		return p, sites.Site{}, notFound
	}
	var s sites.Site
	perm, r := authz.OrgRead, authz.Org(orgID)
	if siteID != nil {
		list, err := h.o.Sites.SitesByIDs(ctx, []uint32{*siteID})
		if err != nil {
			slog.ErrorContext(ctx, "load site", "err", err)
			return p, s, huma.Error500InternalServerError("could not check site access")
		}
		if len(list) == 0 || list[0].OrgID != orgID {
			return p, s, notFound
		}
		s = list[0]
		perm, r = authz.StatsRead, siteResource(s)
	}
	switch d := authz.Decide(p, perm, r); d.Outcome {
	case authz.Allow:
	case authz.NotFound, authz.Forbidden:
		return p, s, notFound
	default:
		return p, s, decisionError(d)
	}
	h.touchOrg(ctx, p, orgID)
	return p, s, nil
}

// ownedEditable reports whether p may change an owned item: its own private item, or a shared one with perm on r
// (authz.Decide refuses an all-sites item, r on the org, to a credential restricted to some sites).
func ownedEditable(p authz.Principal, mine bool, visibility string, perm authz.Permission, r authz.Resource) bool {
	if visibility != sites.SegmentOrg {
		return mine && visibility == sites.SegmentPrivate
	}
	return authz.Decide(p, perm, r).Allowed()
}

// requireOwnedShared authorizes perm on r to change a shared item (or its visibility).
func (h *handlers) requireOwnedShared(ctx context.Context, perm authz.Permission, r authz.Resource) error {
	_, err := h.require(ctx, perm, r)
	return err
}

// editableReport loads a saved report the caller may change (shared ones need dashboards:write: 403).
func (h *handlers) editableReport(ctx context.Context, id int64) (authz.Principal, sites.CustomReport, sites.Site, error) {
	if h.o.CustomReports == nil {
		return authz.Principal{}, sites.CustomReport{}, sites.Site{}, huma.Error503ServiceUnavailable("saved reports are not available")
	}
	r, err := h.o.CustomReports.GetCustomReport(ctx, authz.Tenant(ctx), id) // the org the request is scoped to (pathOrg)
	if err != nil {
		if _, perr := principal(ctx); perr != nil {
			return authz.Principal{}, r, sites.Site{}, perr
		}
		return authz.Principal{}, r, sites.Site{}, reportError(ctx, err)
	}
	p, s, err := h.visibleOwned(ctx, "report", r.OrgID, &r.SiteID, r.Visibility, r.Owner)
	if err == nil && r.Visibility == sites.SegmentOrg {
		_, err = h.require(ctx, authz.DashboardsWrite, siteResource(s))
	}
	return p, r, s, err
}

// editableAnnotation loads an annotation the caller may change (shared ones need annotations:write: 403).
func (h *handlers) editableAnnotation(ctx context.Context, id int64) (authz.Principal, sites.Annotation, sites.Site, error) {
	if h.o.CustomReports == nil {
		return authz.Principal{}, sites.Annotation{}, sites.Site{}, huma.Error503ServiceUnavailable("annotations are not available")
	}
	a, err := h.o.CustomReports.GetAnnotation(ctx, authz.Tenant(ctx), id) // the org the request is scoped to (pathOrg)
	if err != nil {
		if _, perr := principal(ctx); perr != nil {
			return authz.Principal{}, a, sites.Site{}, perr
		}
		return authz.Principal{}, a, sites.Site{}, reportError(ctx, err)
	}
	p, s, err := h.visibleOwned(ctx, "annotation", a.OrgID, &a.SiteID, a.Visibility, a.Owner)
	if err == nil && a.Visibility == sites.SegmentOrg {
		_, err = h.require(ctx, authz.AnnotationsWrite, siteResource(s))
	}
	return p, a, s, err
}

// checkDefinition validates a report definition against the catalog (as checkWidgets does for widgets).
func (h *handlers) checkDefinition(d sites.ReportDefinition) error {
	if err := h.o.Catalog.ValidateSpec(d.Metrics, d.Dimensions, false); err != nil {
		return huma.Error422UnprocessableEntity("definition: " + strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
	}
	if d.Filter != "" {
		return h.checkFilter(d.Filter)
	}
	return nil
}

// checkGroup validates a group's fields and authorizes stats:read on every member (any number for the automatic group);
// empty timezone and currency default to the first member's.
func (h *handlers) checkGroup(ctx context.Context, p authz.Principal, s *sites.Site, memberIDs []uint32) error {
	if s.Name == "" || len([]rune(s.Name)) > 100 {
		return huma.Error422UnprocessableEntity("name must be 1-100 characters")
	}
	if !s.All && (len(memberIDs) < sites.MinGroupSites || len(memberIDs) > sites.MaxGroupSites) {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("a group needs %d-%d websites or apps", sites.MinGroupSites, sites.MaxGroupSites))
	}
	members, err := h.o.Sites.SitesByIDs(ctx, memberIDs)
	if err != nil {
		slog.ErrorContext(ctx, "load sites", "err", err)
		return huma.Error500InternalServerError("could not check site access")
	}
	byID := map[uint32]sites.Site{}
	for _, m := range members {
		byID[m.ID] = m
	}
	for _, id := range memberIDs {
		m, ok := byID[id]
		if !ok || m.OrgID != s.OrgID || !authz.Decide(p, authz.StatsRead, siteResource(m)).Allowed() {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("site %d is not a site of this organization you can read", id))
		}
	}
	if len(memberIDs) > 0 {
		first := byID[memberIDs[0]]
		s.Timezone = cmp.Or(s.Timezone, first.Timezone)
		s.Currency = cmp.Or(s.Currency, first.Currency)
	}
	if _, err := semantic.ParseTimezone(s.Timezone); err != nil {
		return huma.Error422UnprocessableEntity("timezone: " + err.Error())
	}
	if !sites.ValidCurrency(s.Currency) {
		return huma.Error422UnprocessableEntity("currency must be an ISO 4217 code, e.g. EUR")
	}
	return nil
}

func (h *handlers) groupOutput(ctx context.Context, p authz.Principal, id uint32) (*SiteOutput, error) {
	list, err := h.o.Sites.SitesByIDs(ctx, []uint32{id})
	if err != nil || len(list) == 0 {
		return nil, huma.Error500InternalServerError("could not load the group")
	}
	list = h.withGroups(ctx, p, list[0].OrgID, list)
	if len(list) == 0 {
		return nil, errNotFound("site")
	}
	if h.o.SitesChanged != nil {
		h.o.SitesChanged()
	}
	return &SiteOutput{Body: Site{Site: list[0], Features: list[0].FeatureList()}}, nil
}

// queryError maps the errors of every analytics query (semantic layer, query limit, timeout) to problem
// responses, the same on every endpoint: an invalid query is 422 like any other refused request. failed is the
// detail of the 500 for anything else (logged with the cause).
func queryError(ctx context.Context, err error, failed string) error {
	switch {
	case errors.Is(err, semantic.ErrVisitorLevel):
		return decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonVisitorData, Perm: authz.VisitsRead})
	case errors.Is(err, semantic.ErrInvalidQuery):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, querylimit.ErrBusy):
		return busy(err)
	case errors.Is(err, context.DeadlineExceeded):
		return huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range or add filters")
	}
	slog.ErrorContext(ctx, failed, "err", err)
	return huma.Error500InternalServerError(failed)
}

// reportError maps store errors to problem responses.
func reportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrReportNotFound):
		return errNotFound("report")
	case errors.Is(err, sites.ErrAnnotationNotFound):
		return errNotFound("annotation")
	case errors.Is(err, sites.ErrInvalidReport), errors.Is(err, sites.ErrInvalidAnnotation), errors.Is(err, sites.ErrInvalidGroup):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "report store", "err", err)
	return huma.Error500InternalServerError("operation failed")
}

// groupMembers returns the members of group s and authorizes stats:read and perm on every one of them: a member the
// caller cannot read, or lacks perm on, is 403 (never a partial result).
func (h *handlers) groupMembers(ctx context.Context, p authz.Principal, s sites.Site, perm authz.Permission) ([]uint32, error) {
	if h.o.CustomReports == nil {
		return nil, huma.Error503ServiceUnavailable("groups are not available")
	}
	byGroup, err := h.o.CustomReports.GroupsByIDs(ctx, []uint32{s.ID})
	if err != nil {
		slog.ErrorContext(ctx, "group members", "err", err)
		return nil, huma.Error500InternalServerError("could not check site access")
	}
	ids := byGroup[s.ID]
	members, err := h.o.Sites.SitesByIDs(ctx, ids)
	if err != nil {
		slog.ErrorContext(ctx, "load sites", "err", err)
		return nil, huma.Error500InternalServerError("could not check site access")
	}
	if len(ids) == 0 || len(members) != len(ids) {
		return nil, problem(http.StatusForbidden, authz.ReasonRole, ErrGroupMemberDenied.Error())
	}
	for _, m := range members {
		if m.OrgID != s.OrgID || !authz.Decide(p, authz.StatsRead, siteResource(m)).Allowed() {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, ErrGroupMemberDenied.Error())
		}
		if !authz.Decide(p, perm, siteResource(m)).Allowed() {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, fmt.Sprintf("%s is needed on every website and app of this group", perm))
		}
	}
	return ids, nil
}
