package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// list_recordings: session recording metadata (semantic.VisitLog.Recordings). Never the recorded events.

// RecordingLister lists session recordings (behind the query limit).
type RecordingLister interface {
	Recordings(ctx context.Context, orgID, siteID uint32, q semantic.RecordingsQuery) (*semantic.RecordingList, error)
}

// RecordingsInput is the argument of list_recordings.
type RecordingsInput struct {
	SiteID      uint32            `json:"site_id" jsonschema:"The website (site_id from list_sites)."`
	From        string            `json:"from" jsonschema:"First day YYYY-MM-DD, inclusive, in the site's timezone."`
	To          string            `json:"to" jsonschema:"Last day YYYY-MM-DD, inclusive (max 366 days)."`
	Filters     []semantic.Filter `json:"filters,omitempty" jsonschema:"Optional visit filters as in query, e.g. [{\"dimension\":\"device_type\",\"op\":\"eq\",\"values\":[\"mobile\"]}]."`
	MinDuration int               `json:"min_duration,omitempty" jsonschema:"Only recordings at least this many seconds long."`
	MinPages    int               `json:"min_pages,omitempty" jsonschema:"Only recordings of at least this many distinct pages."`
	Cursor      string            `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page."`
	Limit       int               `json:"limit,omitempty" jsonschema:"Recordings per page, 1-100, default 25."`
}

const recordingsDescription = `List the session recordings of a website that started in from..to, newest first: id, start, duration (seconds), pages (distinct paths) and paths in order, size, and the visit (as in the visits log: entry and exit page, channel, country, device, goals, orders). Use it to find recordings worth watching, e.g. visits that reached the checkout but did not order, or long mobile visits; give the user the recording ids, which open in the adnek web UI. Metadata only: the recording itself (what the visitor saw) is never available here. Recordings exist only for visitors who consented, sampled per website. Needs visitor-level access (visits:read) and the organization's MCP visitor-data policy; every call is audited.` + untrustedNote

func (t tools) addRecordings(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Recordings == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_recordings", Title: "List session recordings", Annotations: ann, Description: recordingsDescription,
	}, t.listRecordings)
}

func (t tools) listRecordings(ctx context.Context, req *mcp.CallToolRequest, in RecordingsInput) (*mcp.CallToolResult, semantic.RecordingList, error) {
	p, list, err := t.sites(ctx, req, authz.VisitsRead, in.SiteID)
	if err != nil {
		return nil, semantic.RecordingList{}, err
	}
	s := list[0]
	res, err := t.o.Recordings.Recordings(ctx, s.OrgID, s.ID, semantic.RecordingsQuery{From: in.From, To: in.To,
		Timezone: s.Timezone, Filters: in.Filters, MinDuration: in.MinDuration, MinPages: in.MinPages, Cursor: in.Cursor, Limit: in.Limit})
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, semantic.RecordingList{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, semantic.RecordingList{}, errors.New("query timed out; narrow the date range or add filters")
	case err != nil:
		slog.ErrorContext(ctx, "recordings", "err", err)
		return nil, semantic.RecordingList{}, errors.New("listing recordings failed")
	}
	t.audit(ctx, p, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "visits.read", TargetType: "recordings",
		Details: map[string]any{"view": "list", "from": in.From, "to": in.To, "recordings": len(res.Recordings), "via": "mcp"}})
	out := semantic.RecordingList{NextCursor: res.NextCursor, Recordings: make([]semantic.Recording, len(res.Recordings))}
	for i, r := range res.Recordings { // page paths, referrers and campaigns are visitor-supplied
		r.Paths = slices.Clone(r.Paths)
		for j := range r.Paths {
			r.Paths[j] = clean(r.Paths[j])
		}
		if r.Visit != nil {
			v := *r.Visit
			v.EntryPage, v.ExitPage, v.ReferrerHost = clean(v.EntryPage), clean(v.ExitPage), clean(v.ReferrerHost)
			v.UTMSource, v.UTMMedium, v.UTMCampaign = clean(v.UTMSource), clean(v.UTMMedium), clean(v.UTMCampaign)
			r.Visit = &v
		}
		out.Recordings[i] = r
	}
	tr, err := untrustedResult(out, []string{"recordings.paths", "recordings.visit.entry_page", "recordings.visit.exit_page",
		"recordings.visit.referrer_host", "recordings.visit.utm_source", "recordings.visit.utm_medium", "recordings.visit.utm_campaign"})
	return tr, out, err
}
