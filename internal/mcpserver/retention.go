package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// get_retention: cohort tables (semantic.Engine.Retention), aggregates only.

// RetentionInput is the argument of get_retention.
type RetentionInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
	semantic.RetentionQuery
}

const retentionDescription = `Retention cohorts of a website, app or group: people grouped by the day, week or month (granularity) of their first entry action in from..to (entry: first_visit, goal_id or event_name), and per later period 1..periods how many came back (return: any_visit, goal_id or event_name). Each cohort has size and cells {period, returned, rate 0-1, running}; average is the size-weighted rate over cohorts whose period has ended. running = the period is still in progress.

Use it for "of the users who did their first workout in week X, how many trained in week X+1…X+8" (by user, entry event_name workout, return event_name workout) or "do new visitors come back next month". A person is a consented visitor id (by visitor, default) or a user id (by user): cookieless visitor ids rotate daily, so visitors without consent are never counted; say so when people is 0 (cookieless_visitors tells how many there were). On a group, people are joined across its members only when the organization recognizes that kind of id across websites and apps; otherwise each member counts its own. Aggregates only.`

func (t tools) addRetention(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Retention == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_retention", Title: "Retention cohorts", Annotations: ann, Description: retentionDescription,
	}, t.getRetention)
}

func (t tools) getRetention(ctx context.Context, req *mcp.CallToolRequest, in RetentionInput) (*mcp.CallToolResult, semantic.RetentionResult, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, semantic.RetentionResult{}, err
	}
	s := list[0]
	q := in.RetentionQuery
	if q.Timezone == "" {
		q.Timezone = s.Timezone
	}
	scope := semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID},
		VisitorLevel: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))}
	members, group, err := t.expand(ctx, p, list) // a group: its members, aggregates only
	if err != nil {
		return nil, semantic.RetentionResult{}, err
	}
	if group {
		scope.SiteIDs, scope.VisitorLevel = nil, false
		for _, m := range members {
			scope.SiteIDs = append(scope.SiteIDs, m.ID)
		}
		v := t.crossSite(ctx, s.OrgID)
		q.PerSite = !v.Consented
		if q.By == semantic.RetentionByUser {
			q.PerSite = !v.UserIDs
		}
	}
	res, err := t.o.Retention(ctx, scope, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy), errors.Is(err, semantic.ErrVisitorLevel):
		return nil, semantic.RetentionResult{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, semantic.RetentionResult{}, errors.New("query timed out; narrow the date range or use a coarser granularity")
	case err != nil:
		slog.ErrorContext(ctx, "retention", "err", err)
		return nil, semantic.RetentionResult{}, errors.New("retention failed")
	}
	if t.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited, as in REST
		t.audit(ctx, p, audit.Event{OrgID: s.OrgID, Action: "visits.read", TargetType: "retention",
			Details: map[string]any{"site_ids": scope.SiteIDs, "via": "mcp"}})
	}
	return nil, *res, nil
}
