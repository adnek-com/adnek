package api

import (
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

// Saved Explorer reports, annotations, insights and roll-ups.

// ReportStore stores saved reports, annotations and roll-ups. Errors are sites.ErrReportNotFound,
// sites.ErrInvalidReport, sites.ErrAnnotationNotFound, sites.ErrInvalidAnnotation and sites.ErrInvalidRollup.
type ReportStore interface {
	ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error)
	GetCustomReport(ctx context.Context, id int64) (sites.CustomReport, error)
	CreateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error)
	UpdateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error)
	DeleteCustomReport(ctx context.Context, orgID uint32, id int64) error
	ListAnnotations(ctx context.Context, orgID uint32, siteIDs []uint32, from, to string, o sites.Owner) ([]sites.Annotation, error)
	GetAnnotation(ctx context.Context, id int64) (sites.Annotation, error)
	CreateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error)
	UpdateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error)
	DeleteAnnotation(ctx context.Context, orgID uint32, id int64) error
	RollupReader
	CreateRollup(ctx context.Context, s sites.Site, memberIDs []uint32) (uint32, error)
	UpdateRollup(ctx context.Context, s sites.Site, memberIDs []uint32) error
}

// RollupReader resolves roll-ups to their member sites: Rollups for an org, RollupsByIDs for the roll-ups among ids.
type RollupReader interface {
	Rollups(ctx context.Context, orgID uint32) (map[uint32][]uint32, error)
	RollupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error)
}

// ErrRollupDenied: the caller may read a roll-up but not every one of its member sites.
var ErrRollupDenied = errors.New("this roll-up includes sites you cannot read; ask an admin for access to all of its sites")

// ExpandRollups replaces the roll-ups in list by their member sites (deduplicated, in order) and reports whether it
// expanded any. check authorizes each member; a roll-up with any member the caller may not read is ErrRollupDenied
// (never a silently partial number).
func ExpandRollups(ctx context.Context, rollups RollupReader, store interface {
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error)
}, list []sites.Site, check func(sites.Site) bool) ([]sites.Site, bool, error) {
	if rollups == nil || len(list) == 0 {
		return list, false, nil
	}
	ids := make([]uint32, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	byRollup, err := rollups.RollupsByIDs(ctx, ids)
	if err != nil || len(byRollup) == 0 {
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
		memberIDs, isRollup := byRollup[s.ID]
		if !isRollup {
			add(s)
			continue
		}
		members, err := store.SitesByIDs(ctx, memberIDs)
		if err != nil {
			return nil, false, err
		}
		if len(members) == 0 {
			return nil, false, ErrRollupDenied
		}
		for _, m := range members {
			if m.OrgID != s.OrgID || !check(m) {
				return nil, false, ErrRollupDenied
			}
			add(m)
		}
	}
	return out, true, nil
}

// withRollups marks the roll-ups among list (sites of orgID) and drops those the caller cannot read every member of.
func (h *handlers) withRollups(ctx context.Context, p authz.Principal, orgID uint32, list []sites.Site) []sites.Site {
	if h.o.CustomReports == nil {
		return list
	}
	return MarkRollups(ctx, h.o.CustomReports, h.o.Sites, orgID, list, func(s sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
	})
}

// MarkRollups sets Rollup and RollupSiteIDs on the roll-ups among list (sites of orgID) and drops the roll-ups with a
// member readable reports false for. Lookup errors leave list unmarked.
func MarkRollups(ctx context.Context, rollups RollupReader, store interface {
	ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error)
}, orgID uint32, list []sites.Site, readable func(sites.Site) bool) []sites.Site {
	if len(list) == 0 {
		return list
	}
	byRollup, err := rollups.Rollups(ctx, orgID)
	if err != nil {
		slog.WarnContext(ctx, "list roll-ups", "err", err)
		return list
	}
	if len(byRollup) == 0 {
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
		if m, isRollup := byRollup[s.ID]; isRollup {
			if len(m) == 0 || slices.ContainsFunc(m, func(id uint32) bool { return !ok[id] }) {
				continue
			}
			s.Rollup, s.RollupSiteIDs = true, &m
		}
		out = append(out, s)
	}
	return out
}

// rollupActivity is the earliest first and the latest last event of the members; nil without any.
func rollupActivity(act map[uint32]sites.Activity, members []uint32) (first, last *time.Time) {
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
	SiteID      uint32                 `json:"site_id" doc:"The site (or roll-up) the report belongs to."`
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
	SiteID     uint32 `json:"site_id" doc:"The site (or roll-up) the note belongs to."`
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
	SiteID uint32 `query:"site_id" required:"true" doc:"Site id; for a roll-up also the notes of its member sites."`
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

// RollupFields are the fields of a new roll-up.
type RollupFields struct {
	OrgID    uint32   `json:"org_id,omitempty" doc:"Organization of the roll-up. Optional for tokens and for users with one organization."`
	Name     string   `json:"name" minLength:"1" maxLength:"100"`
	Timezone string   `json:"timezone,omitempty" maxLength:"64" doc:"IANA time zone of the roll-up's day boundaries; default the first member's."`
	Currency string   `json:"currency,omitempty" pattern:"^[A-Z]{3}$" doc:"Revenue currency; default the first member's. Revenue sums only when all members share it."`
	SiteIDs  []uint32 `json:"site_ids" minItems:"2" maxItems:"100" nullable:"false" doc:"Member sites (2-100 tracked sites of the organization, no roll-ups)."`
}

// RollupPatch changes some fields of a roll-up.
type RollupPatch struct {
	Name     *string   `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Timezone *string   `json:"timezone,omitempty" maxLength:"64"`
	Currency *string   `json:"currency,omitempty" pattern:"^[A-Z]{3}$"`
	SiteIDs  *[]uint32 `json:"site_ids,omitempty" minItems:"2" maxItems:"100"`
}

// RollupCreateInput is the request of createRollup.
type RollupCreateInput struct{ Body RollupFields }

// RollupPatchInput is the request of updateRollup.
type RollupPatchInput struct {
	SiteInput
	Body RollupPatch
}

const (
	customReportsDescription = "Saved Explorer reports: a named query definition (metrics, dimensions, interval, filter, chart) of a " +
		"site, computed at query time. Private reports are visible to their creator only; shared (org) reports to everyone " +
		"who can read the site and are changed with dashboards:write. Another user's private report answers 404."
	annotationsDescription = "Annotations are dated notes on a site's charts (a deploy, a campaign, an outage). Shared (org) notes " +
		"are visible to everyone who can read the site and need annotations:write to create or change; private notes need only " +
		"stats:read. Changes are audited."
	rollupsDescription = "A roll-up is a virtual site that reports on several tracked sites of one organization (site_id IN (...)); " +
		"every report, saved report and annotation works on it. It is never tracked. Reading it needs stats:read on the roll-up and " +
		"on every member (else 403, never a partial number); visitor-level data is not available on roll-ups. Day boundaries use " +
		"the roll-up's time zone for all members; revenue sums only across members with the same currency."
)

func registerExplore(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.CustomReports == nil {
			return huma.Error503ServiceUnavailable("saved reports, annotations and roll-ups are not available")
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
		if m, err := o.CustomReports.RollupsByIDs(ctx, ids); err == nil { // a roll-up also shows its members' notes
			for _, id := range m[s.ID] {
				if ms, err := o.Sites.SitesByIDs(ctx, []uint32{id}); err == nil && len(ms) == 1 &&
					authz.Decide(p, authz.StatsRead, siteResource(ms[0])).Allowed() {
					ids = append(ids, id)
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
			return nil, queryError(ctx, err)
		}
		return &InsightsOutput{Body: res}, nil
	})

	// ---- Roll-ups

	huma.Register(api, op(huma.Operation{
		OperationID: "createRollup", Method: http.MethodPost, Path: "/api/v1/rollups", DefaultStatus: http.StatusCreated,
		Summary: "Create a roll-up of several sites", Description: "Needs sites:create on the organization and stats:read on every member. " + rollupsDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesCreate), false), func(ctx context.Context, in *RollupCreateInput) (*SiteOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		orgID := b.OrgID
		if orgID == 0 {
			orgs := readableOrgs(p)
			if len(orgs) != 1 {
				return nil, huma.Error422UnprocessableEntity("org_id is required when you belong to several organizations")
			}
			orgID = orgs[0]
		}
		if _, err := h.require(ctx, authz.SitesCreate, authz.Org(orgID)); err != nil {
			return nil, err
		}
		if err := need(); err != nil {
			return nil, err
		}
		s := sites.Site{OrgID: orgID, Name: strings.TrimSpace(b.Name), Timezone: b.Timezone, Currency: b.Currency}
		if err := h.checkRollup(ctx, p, &s, b.SiteIDs); err != nil {
			return nil, err
		}
		id, err := o.CustomReports.CreateRollup(ctx, s, b.SiteIDs)
		if err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: orgID, SiteID: id, Action: "site.created", TargetType: "site", TargetID: fmt.Sprint(id),
			Details: map[string]any{"name": s.Name, "rollup_site_ids": b.SiteIDs}})
		return h.rollupOutput(ctx, p, id)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateRollup", Method: http.MethodPatch, Path: "/api/v1/rollups/{id}",
		Summary: "Change a roll-up's name, time zone, currency or members", Description: "Omitted fields stay as they are. Needs sites:manage " +
			"on the roll-up and stats:read on every member. Delete a roll-up with deleteSite. " + rollupsDescription,
		Tags: []string{"sites"},
	}, string(authz.SitesManage), false), func(ctx context.Context, in *RollupPatchInput) (*SiteOutput, error) {
		p, s, err := h.site(ctx, authz.SitesManage, in.ID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		current, err := o.CustomReports.RollupsByIDs(ctx, []uint32{s.ID})
		if err != nil {
			return nil, reportError(ctx, err)
		}
		members, isRollup := current[s.ID]
		if !isRollup {
			return nil, huma.Error422UnprocessableEntity("site is not a roll-up; change it with updateSite")
		}
		b := in.Body
		set(&s.Name, b.Name)
		set(&s.Timezone, b.Timezone)
		set(&s.Currency, b.Currency)
		set(&members, b.SiteIDs)
		s.Name = strings.TrimSpace(s.Name)
		if err := h.checkRollup(ctx, p, &s, members); err != nil {
			return nil, err
		}
		if err := o.CustomReports.UpdateRollup(ctx, s, members); err != nil {
			return nil, reportError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "site.updated", TargetType: "site", TargetID: fmt.Sprint(s.ID),
			Details: map[string]any{"name": s.Name, "timezone": s.Timezone, "currency": s.Currency, "rollup_site_ids": members}})
		return h.rollupOutput(ctx, p, s.ID)
	})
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
	editable := mine && r.Visibility == sites.SegmentPrivate
	if r.Visibility == sites.SegmentOrg {
		editable = authz.Decide(p, authz.DashboardsWrite, siteResource(s)).Allowed()
	}
	return CustomReport{CustomReport: r, Mine: mine, Editable: editable}
}

func annotationView(p authz.Principal, a sites.Annotation, s sites.Site) Annotation {
	mine := a.OwnedBy(SegmentOwner(p))
	editable := mine && a.Visibility == sites.SegmentPrivate
	if a.Visibility == sites.SegmentOrg { // on a roll-up, a member's note is checked on the member
		editable = authz.Decide(p, authz.AnnotationsWrite, authz.Site(s.OrgID, a.SiteID, s.VisitorLogEnabled)).Allowed()
	}
	return Annotation{Annotation: a, Mine: mine, Editable: editable}
}

// visibleItem authorizes reading an item of siteID with visibility and owner: other users' private items, unknown
// sites and sites the caller cannot read are the same 404 (a 403 would confirm the item exists).
func (h *handlers) visibleItem(ctx context.Context, what string, orgID, siteID uint32, visibility string, owner sites.Owner) (authz.Principal, sites.Site, error) {
	p, err := principal(ctx)
	if err != nil {
		return p, sites.Site{}, err
	}
	notFound := errNotFound(what)
	if visibility == sites.SegmentPrivate && !(sites.CustomReport{Owner: owner}).OwnedBy(SegmentOwner(p)) {
		return p, sites.Site{}, notFound
	}
	list, err := h.o.Sites.SitesByIDs(ctx, []uint32{siteID})
	if err != nil {
		slog.ErrorContext(ctx, "load site", "err", err)
		return p, sites.Site{}, huma.Error500InternalServerError("could not check site access")
	}
	if len(list) == 0 || list[0].OrgID != orgID {
		return p, sites.Site{}, notFound
	}
	s := list[0]
	switch d := authz.Decide(p, authz.StatsRead, siteResource(s)); d.Outcome {
	case authz.Allow:
	case authz.NotFound, authz.Forbidden:
		return p, s, notFound
	default:
		return p, s, decisionError(d)
	}
	h.touchOrg(ctx, p, orgID)
	return p, s, nil
}

// editableReport loads a saved report the caller may change (shared ones need dashboards:write: 403).
func (h *handlers) editableReport(ctx context.Context, id int64) (authz.Principal, sites.CustomReport, sites.Site, error) {
	if h.o.CustomReports == nil {
		return authz.Principal{}, sites.CustomReport{}, sites.Site{}, huma.Error503ServiceUnavailable("saved reports are not available")
	}
	r, err := h.o.CustomReports.GetCustomReport(ctx, id)
	if err != nil {
		if _, perr := principal(ctx); perr != nil {
			return authz.Principal{}, r, sites.Site{}, perr
		}
		return authz.Principal{}, r, sites.Site{}, reportError(ctx, err)
	}
	p, s, err := h.visibleItem(ctx, "report", r.OrgID, r.SiteID, r.Visibility, r.Owner)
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
	a, err := h.o.CustomReports.GetAnnotation(ctx, id)
	if err != nil {
		if _, perr := principal(ctx); perr != nil {
			return authz.Principal{}, a, sites.Site{}, perr
		}
		return authz.Principal{}, a, sites.Site{}, reportError(ctx, err)
	}
	p, s, err := h.visibleItem(ctx, "annotation", a.OrgID, a.SiteID, a.Visibility, a.Owner)
	if err == nil && a.Visibility == sites.SegmentOrg {
		_, err = h.require(ctx, authz.AnnotationsWrite, siteResource(s))
	}
	return p, a, s, err
}

// checkDefinition validates a report definition against the catalog (as checkWidgets does for widgets).
func (h *handlers) checkDefinition(d sites.ReportDefinition) error {
	metrics := map[string]bool{}
	for _, m := range h.o.Catalog.Metrics() {
		metrics[m.ID] = true
	}
	for _, m := range d.Metrics {
		if !metrics[m] && !goalMetricRe.MatchString(m) {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("definition: unknown metric %q", m))
		}
	}
	dims := h.o.Catalog.DimensionsFor(false)
	for _, id := range d.Dimensions {
		if !slices.ContainsFunc(dims, func(x semantic.Dimension) bool { return x.ID == id }) && !strings.Contains(id, "props.") {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("definition: dimension %q is unknown or visitor-level", id))
		}
	}
	if d.Filter != "" {
		return h.checkFilter(d.Filter)
	}
	return nil
}

// checkRollup validates a roll-up's fields and authorizes stats:read on every member; empty timezone and currency
// default to the first member's.
func (h *handlers) checkRollup(ctx context.Context, p authz.Principal, s *sites.Site, memberIDs []uint32) error {
	if s.Name == "" || len([]rune(s.Name)) > 100 {
		return huma.Error422UnprocessableEntity("name must be 1-100 characters")
	}
	if len(memberIDs) < sites.MinRollupSites || len(memberIDs) > sites.MaxRollupSites {
		return huma.Error422UnprocessableEntity(fmt.Sprintf("a roll-up needs %d-%d sites", sites.MinRollupSites, sites.MaxRollupSites))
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
	first := byID[memberIDs[0]]
	if s.Timezone == "" {
		s.Timezone = first.Timezone
	}
	if s.Currency == "" {
		s.Currency = first.Currency
	}
	if _, err := semantic.ParseTimezone(s.Timezone); err != nil {
		return huma.Error422UnprocessableEntity("timezone: " + err.Error())
	}
	if !sites.ValidCurrency(s.Currency) {
		return huma.Error422UnprocessableEntity("currency must be an ISO 4217 code, e.g. EUR")
	}
	return nil
}

func (h *handlers) rollupOutput(ctx context.Context, p authz.Principal, id uint32) (*SiteOutput, error) {
	list, err := h.o.Sites.SitesByIDs(ctx, []uint32{id})
	if err != nil || len(list) == 0 {
		return nil, huma.Error500InternalServerError("could not load the roll-up")
	}
	list = h.withRollups(ctx, p, list[0].OrgID, list)
	if len(list) == 0 {
		return nil, errNotFound("site")
	}
	if h.o.SitesChanged != nil {
		h.o.SitesChanged()
	}
	return &SiteOutput{Body: Site{Site: list[0]}}, nil
}

// queryError maps semantic and query-limit errors to problem responses (as runQuery).
func queryError(ctx context.Context, err error) error {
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
	slog.ErrorContext(ctx, "run query", "err", err)
	return huma.Error500InternalServerError("query failed")
}

// reportError maps store errors to problem responses.
func reportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrReportNotFound):
		return errNotFound("report")
	case errors.Is(err, sites.ErrAnnotationNotFound):
		return errNotFound("annotation")
	case errors.Is(err, sites.ErrInvalidReport), errors.Is(err, sites.ErrInvalidAnnotation), errors.Is(err, sites.ErrInvalidRollup):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "report store", "err", err)
	return huma.Error500InternalServerError("operation failed")
}
