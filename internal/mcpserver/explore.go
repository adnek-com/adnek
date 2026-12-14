package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Saved reports, annotations, insights and groups.

// ExploreStore reads saved reports and groups and reads and writes annotations (internal/storage/postgres).
type ExploreStore interface {
	api.GroupReader
	ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error)
	ListAnnotations(ctx context.Context, orgID uint32, siteIDs []uint32, from, to string, o sites.Owner) ([]sites.Annotation, error)
	CreateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error)
}

// ReportsInput is the argument of list_reports.
type ReportsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// ReportsOutput is the result of list_reports.
type ReportsOutput struct {
	Reports []sites.CustomReport `json:"reports"`
}

// AnnotationsInput is the argument of list_annotations.
type AnnotationsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	From   string `json:"from" jsonschema:"First day, YYYY-MM-DD."`
	To     string `json:"to" jsonschema:"Last day, YYYY-MM-DD."`
}

// AnnotationsOutput is the result of list_annotations.
type AnnotationsOutput struct {
	Annotations []sites.Annotation `json:"annotations"`
}

// CreateAnnotationInput is the argument of create_annotation.
type CreateAnnotationInput struct {
	SiteID     uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	Day        string `json:"day" jsonschema:"The day to mark, YYYY-MM-DD in the site's timezone (e.g. the day of a deploy)."`
	EndDay     string `json:"end_day,omitempty" jsonschema:"Optional last day (inclusive) for a range such as a campaign."`
	Note       string `json:"note" jsonschema:"The note, 1-500 characters, e.g. 'Deployed v2.4: new checkout'."`
	Visibility string `json:"visibility,omitempty" jsonschema:"org (default): shown to everyone who can read the site; private: only to this token's user or service account."`
}

// InsightsInput is the argument of get_insights.
type InsightsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites; a group compares all its websites and apps)."`
	semantic.InsightsQuery
}

const (
	insightsDescription = `Find what changed: "movers and shakers" between a period and its comparison period (default: the same number of days right before).

Returns the metric total of both periods and, per dimension, the values with the biggest absolute rises (risers) and falls (fallers) and the biggest relative changes (relative), each with current, previous, change, change_pct and contribution (share of the total change, percent). Values below min_volume in both periods are ignored as noise (default 1% of the larger total, at least 10).

Use it first when asked why traffic or conversions went up or down, then drill in with query. Metric: a count or currency metric (default visitors). Example: {"site_id":1,"from":"2026-03-01","to":"2026-03-07","timezone":"Europe/Berlin","metric":"visits"}` + untrustedNote
	annotationsToolDescription  = "List the annotations (dated notes such as deploys, campaigns or outages) of a site that overlap from-to: id, day, end_day (ranges), note, author, visibility. Check them before explaining a change in the numbers."
	createAnnotationDescription = "Annotate a day (or a range) on a site's charts, e.g. a deploy, a release, a campaign start or an outage, so people and agents can relate changes in the numbers to it. " +
		"Needs the annotations:write scope for shared notes and the organization's MCP write policy. The note is shown as a marker on the site's time-series charts and is audited."
	reportsToolDescription = "List the saved Explorer reports of a site (shared ones and the token owner's): name, description and definition " +
		"(metrics, dimensions, interval, filter in Matomo segment syntax, sort, limit, chart, pinned period). Run one by passing its definition to query."
)

// addExplore registers list_reports, list_annotations, create_annotation and get_insights.
func (t tools) addExplore(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_insights", Title: "Find movers and shakers", Annotations: ann, Description: insightsDescription,
	}, t.getInsights)
	if t.o.Explore == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_reports", Title: "List saved reports", Annotations: ann, Description: reportsToolDescription,
	}, t.listReports)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_annotations", Title: "List annotations", Annotations: ann, Description: annotationsToolDescription,
	}, t.listAnnotations)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "create_annotation", Title: "Annotate a day", Description: createAnnotationDescription,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: new(bool)},
	}, t.createAnnotation)
}

// expand replaces groups in list by their members (api.ExpandGroups); expanded results are aggregates only.
func (t tools) expand(ctx context.Context, p authz.Principal, list []sites.Site) ([]sites.Site, bool, error) {
	if t.o.Explore == nil {
		return list, false, nil
	}
	out, ok, err := api.ExpandGroups(ctx, t.o.Explore, t.o.Sites, list, func(s sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
	})
	if err != nil && !errors.Is(err, api.ErrGroupMemberDenied) {
		slog.ErrorContext(ctx, "expand groups", "err", err)
		err = errors.New("could not check site access")
	}
	return out, ok, err
}

func (t tools) getInsights(ctx context.Context, req *mcp.CallToolRequest, in InsightsInput) (*mcp.CallToolResult, semantic.Insights, error) {
	_, _, scope, err := t.aggScope(ctx, req, in.SiteID) // insight.go
	if err != nil {
		return nil, semantic.Insights{}, err
	}
	q := in.InsightsQuery
	q.SiteIDs = scope.SiteIDs
	res, err := t.o.Catalog.RunInsights(ctx, t.o.Engine.Run, scope, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, semantic.Insights{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, semantic.Insights{}, errors.New("query timed out; narrow the date range or the dimensions")
	case err != nil:
		slog.ErrorContext(ctx, "insights", "err", err)
		return nil, semantic.Insights{}, errors.New("insights failed")
	}
	for i := range res.Dimensions {
		for _, l := range [][]semantic.Mover{res.Dimensions[i].Risers, res.Dimensions[i].Fallers, res.Dimensions[i].Relative} {
			for j := range l {
				l[j].Value = clean(l[j].Value)
			}
		}
	}
	tr, err := untrustedResult(res, []string{"value"})
	return tr, *res, err
}

func (t tools) listReports(ctx context.Context, req *mcp.CallToolRequest, in ReportsInput) (*mcp.CallToolResult, ReportsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, ReportsOutput{}, err
	}
	rs, err := t.o.Explore.ListCustomReports(ctx, list[0].OrgID, in.SiteID, api.SegmentOwner(p))
	if err != nil {
		slog.ErrorContext(ctx, "list reports", "err", err)
		return nil, ReportsOutput{}, errors.New("could not list reports")
	}
	if rs == nil {
		rs = []sites.CustomReport{}
	}
	out := ReportsOutput{Reports: rs}
	tr, err := untrustedResult(out, []string{"name", "description"}) // written by org members, not by us
	return tr, out, err
}

func (t tools) listAnnotations(ctx context.Context, req *mcp.CallToolRequest, in AnnotationsInput) (*mcp.CallToolResult, AnnotationsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, AnnotationsOutput{}, err
	}
	ids := []uint32{in.SiteID}
	if members, _, err := t.expand(ctx, p, list); err == nil {
		for _, m := range members {
			if m.ID != in.SiteID {
				ids = append(ids, m.ID)
			}
		}
	}
	as, err := t.o.Explore.ListAnnotations(ctx, list[0].OrgID, ids, in.From, in.To, api.SegmentOwner(p))
	if errors.Is(err, sites.ErrInvalidAnnotation) {
		return nil, AnnotationsOutput{}, err
	}
	if err != nil {
		slog.ErrorContext(ctx, "list annotations", "err", err)
		return nil, AnnotationsOutput{}, errors.New("could not list annotations")
	}
	if as == nil {
		as = []sites.Annotation{}
	}
	out := AnnotationsOutput{Annotations: as}
	tr, err := untrustedResult(out, []string{"note", "author"})
	return tr, out, err
}

func (t tools) createAnnotation(ctx context.Context, req *mcp.CallToolRequest, in CreateAnnotationInput) (*mcp.CallToolResult, sites.Annotation, error) {
	vis := in.Visibility
	if vis == "" {
		vis = sites.SegmentOrg
	}
	perm := authz.AnnotationsWrite
	if vis == sites.SegmentPrivate {
		perm = authz.StatsRead
	}
	p, list, err := t.sites(ctx, req, perm, in.SiteID)
	if err != nil {
		return nil, sites.Annotation{}, err
	}
	s := list[0]
	// A private note needs only stats:read, but it is still a change: like a shared one it needs annotations:write in
	// the org's MCP scope ceiling (Decide checked the ceiling for perm).
	if !authz.Covers(p.Policies[s.OrgID].MCPScopeCeiling, authz.AnnotationsWrite) {
		return nil, sites.Annotation{}, errWritesOff
	}
	a := sites.Annotation{OrgID: s.OrgID, SiteID: s.ID, Day: in.Day, EndDay: in.EndDay, Note: in.Note, Visibility: vis, Owner: api.SegmentOwner(p)}
	if vis == sites.SegmentPrivate && a.Owner == (sites.Owner{}) {
		return nil, sites.Annotation{}, errors.New("this token has no user or service account to own a private note; use visibility org")
	}
	a, err = t.o.Explore.CreateAnnotation(ctx, a)
	if errors.Is(err, sites.ErrInvalidAnnotation) {
		return nil, sites.Annotation{}, err
	}
	if err != nil {
		slog.ErrorContext(ctx, "create annotation", "err", err)
		return nil, sites.Annotation{}, errors.New("could not create the annotation")
	}
	t.audit(ctx, p, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "annotation.created", TargetType: "annotation",
		TargetID: strconv.FormatInt(a.ID, 10), Details: map[string]any{"day": a.Day, "visibility": a.Visibility, "via": "mcp"}})
	return nil, a, nil
}

// audit writes e with the token's actor and credential.
func (t tools) audit(ctx context.Context, p authz.Principal, e audit.Event) {
	e.CredentialType, e.CredentialID, e.OAuthClientID, e.RequestID = string(p.Cred.Type), p.Cred.ID, p.Cred.ClientID, p.RequestID
	switch p.Kind {
	case authz.KindUser:
		e.ActorType, e.ActorID = audit.ActorUser, p.UserID
	case authz.KindServiceAccount:
		e.ActorType, e.ActorID = audit.ActorServiceAccount, p.ServiceAccountID
	default:
		e.ActorType = audit.ActorAnonymous
	}
	t.o.Audit.Write(ctx, e)
}
