package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// The visits log and visitor profiles (visitor-level data, visits:read): list_visits, get_visit, get_visitor_profile
// mirror GET /api/v1/sites/{id}/visits, …/visits/{visit_id}, …/visitors/{visitor_id} and …/users/{user_id}. authz.Decide
// also applies the site's visitor-log switch and, for OAuth connections, the org's MCP visitor-data policy. Every call
// is audited as visits.read, as in REST.

// VisitsInput is the argument of list_visits.
type VisitsInput struct {
	SiteID    uint32            `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	From      string            `json:"from,omitempty" jsonschema:"First day YYYY-MM-DD in the site's timezone; default today."`
	To        string            `json:"to,omitempty" jsonschema:"Last day YYYY-MM-DD; default today (max 366 days)."`
	Filters   []semantic.Filter `json:"filters,omitempty" jsonschema:"Optional filters as in query; they select visits (event-level filters keep visits with a matching action)."`
	SegmentID int64             `json:"segment_id,omitempty" jsonschema:"Optional saved segment from list_segments; ANDed with filters."`
	Cursor    string            `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page."`
	Limit     int               `json:"limit,omitempty" jsonschema:"Visits per page, 1-100, default 25."`
}

// VisitInput is the argument of get_visit.
type VisitInput struct {
	SiteID  uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	VisitID string `json:"visit_id" jsonschema:"Opaque visit id from list_visits."`
}

// VisitorInput is the argument of get_visitor_profile.
type VisitorInput struct {
	SiteID    uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	VisitorID string `json:"visitor_id,omitempty" jsonschema:"Opaque visitor id from list_visits (one of visitor_id and user_id)."`
	UserID    string `json:"user_id,omitempty" jsonschema:"Pseudonymised user id (64 hex characters) as the user_id dimension shows it."`
}

// VisitorProfileOutput is the result of get_visitor_profile: one of the two profiles.
type VisitorProfileOutput struct {
	Visitor *semantic.VisitorProfile `json:"visitor,omitempty"`
	User    *semantic.UserProfile    `json:"user,omitempty"`
	Note    string                   `json:"note,omitempty" jsonschema:"Set when this connection's max_range_days cut the profile's lookback."`
}

const visitsNote = " Visitor-level data: needs visits:read, the website's visitor log and, for OAuth connections, the organization's MCP visitor-data policy; every call is audited. No IP addresses or user agents; ids are opaque keys. Orders, revenue and ecommerce actions are left out where commerce data is not allowed, exceptions where error texts are not."

const (
	visitsDescription  = `List the visits of a website or app that started in from..to (site timezone), newest first, one row per visit: id, visitor_id, start, duration (seconds), actions, pageviews, events, entry and exit page, channel, referrer and campaign, country/region/city, device, OS and browser family, converted goals. Paged with next_cursor. Use it to look at individual journeys (e.g. visits that reached /checkout without converting: filters), then get_visit for one visit's actions.` + visitsNote + untrustedNote
	visitDescription   = `One visit of list_visits with its actions in order (pageviews, site searches, events, outlinks, downloads): time, offset and time to the next action, path, title, event name or link target, value, revenue, goals converted, and the visit's recording ids.` + visitsNote + untrustedNote
	profileDescription = `A visitor profile: every visit of one visitor_id (list_visits; cookieless ids rotate daily, so their profile covers one day; consented ids the last 366 days), or of one user_id (every visit with an action carrying the pseudonymised user id, from every device, last 366 days), at most 200 visits, with totals, devices, locations, goals and orders.` + visitsNote + untrustedNote
)

// visitorSite authorizes visits:read on one site.
func (t tools) visitorSite(ctx context.Context, req *mcp.CallToolRequest, id uint32) (authz.Principal, sites.Site, error) {
	p, list, err := t.sites(ctx, req, authz.VisitsRead, id)
	if err != nil {
		return p, sites.Site{}, err
	}
	return p, list[0], nil
}

func (t tools) listVisits(ctx context.Context, req *mcp.CallToolRequest, in VisitsInput) (*mcp.CallToolResult, semantic.VisitList, error) {
	p, s, err := t.visitorSite(ctx, req, in.SiteID)
	if err != nil {
		return nil, semantic.VisitList{}, err
	}
	filters := in.Filters
	if in.SegmentID != 0 {
		seg, err := t.segmentFilters(ctx, p, []sites.Site{s}, in.SegmentID)
		if err != nil {
			return nil, semantic.VisitList{}, err
		}
		filters = append(filters, seg...)
	}
	if err := t.checkFilters(p, s.OrgID, filters); err != nil {
		return nil, semantic.VisitList{}, err
	}
	today := time.Now().In(siteLoc(s)).Format(time.DateOnly)
	from, to := cmp.Or(in.From, today), cmp.Or(in.To, today)
	if err := checkWindow(p, from, to, 0, ""); err != nil { // the defaulted period (checkPeriod saw the arguments)
		return nil, semantic.VisitList{}, err
	}
	res, err := t.o.Visits.Visits(ctx, s.OrgID, s.ID, semantic.VisitsQuery{From: from, To: to, Timezone: s.Timezone,
		Filters: filters, Cursor: in.Cursor, Limit: cmp.Or(in.Limit, 25)})
	if err != nil {
		return nil, semantic.VisitList{}, visitsError(ctx, err, "visit")
	}
	t.audit(ctx, p, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "visits.read", TargetType: "visits_log",
		Details: map[string]any{"view": "list", "from": from, "to": to, "filters": len(filters), "segment_id": in.SegmentID,
			"visits": len(res.Visits), "via": "mcp"}})
	out := semantic.VisitList{NextCursor: res.NextCursor, Visits: make([]semantic.Visit, len(res.Visits))}
	denied := p.DeniedClasses(s.OrgID)
	for i, v := range res.Visits {
		out.Visits[i] = limitVisit(cleanVisit(v), denied)
	}
	return nil, out, nil
}

func (t tools) getVisit(ctx context.Context, req *mcp.CallToolRequest, in VisitInput) (*mcp.CallToolResult, semantic.VisitDetail, error) {
	p, s, err := t.visitorSite(ctx, req, in.SiteID)
	if err != nil {
		return nil, semantic.VisitDetail{}, err
	}
	ctx, _, _ = limitSince(ctx, p, time.Time{}) // max_range_days: a visit that started before it is not found
	res, vid, err := t.o.Visits.Visit(ctx, s.OrgID, s.ID, in.VisitID)
	if err != nil {
		return nil, semantic.VisitDetail{}, visitsError(ctx, err, "visit")
	}
	t.auditVisitor(ctx, p, s, "visitor", fmt.Sprintf("%016x", vid), "visit", len(res.ActionList))
	denied := p.DeniedClasses(s.OrgID)
	out := *res
	out.Visit = limitVisit(cleanVisit(res.Visit), denied)
	out.ActionList = make([]semantic.VisitAction, 0, len(res.ActionList))
	for _, a := range res.ActionList {
		if hiddenAction(a.Type, denied) {
			continue
		}
		a.Path, a.Title, a.Name, a.Search = clean(a.Path), clean(a.Title), clean(a.Name), clean(a.Search)
		out.ActionList = append(out.ActionList, a)
	}
	return nil, out, nil
}

func (t tools) getVisitorProfile(ctx context.Context, req *mcp.CallToolRequest, in VisitorInput) (*mcp.CallToolResult, VisitorProfileOutput, error) {
	if (in.VisitorID == "") == (in.UserID == "") {
		return nil, VisitorProfileOutput{}, errors.New("pass exactly one of visitor_id and user_id")
	}
	p, s, err := t.visitorSite(ctx, req, in.SiteID)
	if err != nil {
		return nil, VisitorProfileOutput{}, err
	}
	ctx, first, note := limitSince(ctx, p, time.Now().AddDate(0, 0, -semantic.ProfileDays)) // max_range_days: a fixed window
	var out VisitorProfileOutput
	var sum *semantic.ProfileSummary
	if in.VisitorID != "" {
		res, vid, err := t.o.Visits.Visitor(ctx, s.OrgID, s.ID, in.VisitorID)
		if err != nil {
			return nil, VisitorProfileOutput{}, visitsError(ctx, err, "visitor")
		}
		t.auditVisitor(ctx, p, s, "visitor", fmt.Sprintf("%016x", vid), "profile", res.VisitCount)
		cp := *res
		out.Visitor, sum = &cp, &cp.ProfileSummary
	} else {
		res, err := t.o.Visits.User(ctx, s.OrgID, s.ID, in.UserID)
		if err != nil {
			return nil, VisitorProfileOutput{}, visitsError(ctx, err, "user")
		}
		t.auditVisitor(ctx, p, s, "user", in.UserID, "profile", res.VisitCount)
		cp := *res
		out.User, sum = &cp, &cp.ProfileSummary
	}
	denied := p.DeniedClasses(s.OrgID)
	visits := make([]semantic.Visit, len(sum.Visits))
	for i, v := range sum.Visits {
		visits[i] = limitVisit(cleanVisit(v), denied)
	}
	sum.Visits = visits
	if slices.Contains(denied, semantic.ClassCommerce) {
		sum.Orders, sum.OrderRevenue, sum.GoalRevenue = 0, 0, nil
	}
	if note != "" && sum.From.Equal(first) { // a cookieless id's day after first was not cut
		out.Note = note
	}
	return nil, out, nil
}

// auditVisitor writes one visits.read event for a visit or profile view; the visitor or user appears only as the HMAC of
// its stored id (as in REST).
func (t tools) auditVisitor(ctx context.Context, p authz.Principal, s sites.Site, targetType, id, view string, n int) {
	target := ""
	if t.o.AuditIDs != nil {
		target = t.o.AuditIDs.Hash(s.OrgID, id)
	}
	t.audit(ctx, p, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "visits.read", TargetType: targetType, TargetID: target,
		Details: map[string]any{"view": view, "rows": n, "via": "mcp"}})
}

// cleanVisit cleans the visitor-supplied strings of a visit (pages, referrer, campaign).
func cleanVisit(v semantic.Visit) semantic.Visit {
	v.EntryPage, v.ExitPage, v.ReferrerHost = clean(v.EntryPage), clean(v.ExitPage), clean(v.ReferrerHost)
	v.UTMSource, v.UTMMedium, v.UTMCampaign = clean(v.UTMSource), clean(v.UTMMedium), clean(v.UTMCampaign)
	return v
}

// limitVisit leaves out of a visit what the denied classes keep from MCP: its orders, order and goal revenue (commerce).
func limitVisit(v semantic.Visit, denied []string) semantic.Visit {
	if slices.Contains(denied, semantic.ClassCommerce) {
		v.Orders, v.OrderRevenue, v.GoalRevenue = 0, 0, nil
	}
	return v
}

// hiddenAction reports whether the denied classes keep a visit action of type typ from MCP: ecommerce actions
// (commerce: order ids, products, revenue) and exceptions (error_text: their type and message).
func hiddenAction(typ string, denied []string) bool {
	switch typ {
	case event.TypeOrder, event.TypeRefund, event.TypeCartUpdate, event.TypeProductView:
		return slices.Contains(denied, semantic.ClassCommerce)
	case event.TypeException:
		return slices.Contains(denied, semantic.ClassErrorText)
	}
	return false
}

// visitColumns names a visit's visitor-supplied fields under prefix.
func visitColumns(prefix string) []string {
	out := []string{}
	for _, f := range []string{"entry_page", "exit_page", "referrer_host", "utm_source", "utm_medium", "utm_campaign"} {
		out = append(out, prefix+f)
	}
	return out
}

// siteLoc is the site's time zone, UTC if unknown.
func siteLoc(s sites.Site) *time.Location {
	if loc, err := time.LoadLocation(s.Timezone); err == nil && s.Timezone != "" {
		return loc
	}
	return time.UTC
}

func visitsError(ctx context.Context, err error, what string) error {
	switch {
	case errors.Is(err, semantic.ErrVisitNotFound):
		return errors.New(what + " not found")
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("query timed out; narrow the range or add filters")
	}
	slog.ErrorContext(ctx, "visits log", "err", err)
	return errors.New("visits log failed")
}
