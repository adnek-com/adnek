package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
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
	WriteOptions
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
	annotationsToolDescription = "List the annotations (dated notes such as deploys, campaigns or outages) of a site that overlap from-to: id, day, end_day (ranges), note, author (email addresses masked), visibility. Check them before explaining a change in the numbers."
	reportsToolDescription     = "List the saved Explorer reports of a site (shared ones and the token owner's): name, description and definition " +
		"(metrics, dimensions, interval, filter in Matomo segment syntax, sort, limit, chart, pinned period). Run one with run_saved_report."
	runSavedReportDescription = "Run a saved Explorer report (id from list_reports) of a site for a period: its metrics, dimensions, interval, " +
		"filter, sort and row limit, with your own access (sites, data classes, longest period). from and to are required (a pinned " +
		"period of the report is not applied); timezone defaults to the site's; compare_from/compare_to add a comparison period. " +
		"Returns the result as query does, with next_cursor for more rows (repeat the call with the same arguments plus cursor)." + untrustedNote
)

// RunReportInput is the argument of run_saved_report.
type RunReportInput struct {
	SiteID      uint32 `json:"site_id" jsonschema:"The website, app or group the report is listed on (site_id from list_sites)."`
	ID          int64  `json:"id" jsonschema:"The saved report (id from list_reports)."`
	From        string `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To          string `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone    string `json:"timezone,omitempty" jsonschema:"IANA time zone of day boundaries and time buckets; default: the site's."`
	CompareFrom string `json:"compare_from,omitempty" jsonschema:"Optional first day of a comparison period, YYYY-MM-DD (with compare_to)."`
	CompareTo   string `json:"compare_to,omitempty" jsonschema:"Optional last day of the comparison period, inclusive."`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page: repeat the call with the same arguments plus cursor for the next rows."`
}

// runSavedReport runs a saved report as a query of the caller (query: sites, groups, classes, periods, audit, untrusted
// marking all apply as they do for query).
func (t tools) runSavedReport(ctx context.Context, req *mcp.CallToolRequest, in RunReportInput) (*mcp.CallToolResult, QueryOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, QueryOutput{}, err
	}
	r, err := t.reportOf(ctx, p, list[0], in.ID)
	if err != nil {
		return nil, QueryOutput{}, err
	}
	def := r.Definition
	q := semantic.Query{SiteIDs: []uint32{in.SiteID}, From: in.From, To: in.To, Timezone: cmp.Or(in.Timezone, list[0].Timezone),
		Metrics: def.Metrics, Dimensions: def.Dimensions, Interval: def.Interval, Limit: cmp.Or(def.Limit, 50),
		CompareFrom: in.CompareFrom, CompareTo: in.CompareTo}
	if def.Filter != "" {
		if q.Filters, err = t.o.Catalog.ParseSegment(def.Filter); err != nil {
			return nil, QueryOutput{}, errors.New("the report's filter is not valid any more: " + err.Error())
		}
	}
	if def.SortField != "" {
		q.Sort = []semantic.Sort{{Field: def.SortField, Desc: def.SortDesc}}
	}
	return t.query(ctx, req, QueryInput{Query: q, Cursor: in.Cursor})
}

// expand replaces groups in list by their members (sites.ExpandGroups); expanded results are aggregates only.
func (t tools) expand(ctx context.Context, p authz.Principal, list []sites.Site) ([]sites.Site, bool, error) {
	if t.o.Explore == nil {
		return list, false, nil
	}
	out, ok, err := sites.ExpandGroups(ctx, t.o.Explore, t.o.Sites, list, func(s sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
	})
	if err != nil && !errors.Is(err, sites.ErrGroupMemberDenied) {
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
	return nil, *res, nil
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
	return nil, out, nil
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
	out := AnnotationsOutput{Annotations: maskAuthors(as)}
	return nil, out, nil
}

// maskAuthors masks the email address an annotation's author may be (a member without a name) as list_members does.
func maskAuthors(as []sites.Annotation) []sites.Annotation {
	for i := range as {
		as[i].Author = emailLike.ReplaceAllStringFunc(as[i].Author, api.MaskEmail)
	}
	return as
}

// audit writes e with the token's actor and credential.
func (t tools) audit(ctx context.Context, p authz.Principal, e audit.Event) {
	e.CredentialType, e.CredentialID, e.OAuthClientID, e.RequestID = string(p.Cred.Type), p.Cred.ID, p.Cred.ClientID, p.RequestID
	if c, ok := ctx.Value(clientCtxKey{}).(iam.Client); ok { // HTTP: address and user agent family, as in REST
		e.IP, e.UserAgent = c.IP, c.UserAgent
	}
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
