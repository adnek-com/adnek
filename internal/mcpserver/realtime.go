package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// RealtimeSource returns a site's live snapshot (shared per site with the REST API).
type RealtimeSource interface {
	Realtime(ctx context.Context, orgID, siteID uint32) (*semantic.Realtime, error)
}

// RealtimeInput is the argument of get_realtime.
type RealtimeInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// RealtimeOutput is the result of get_realtime: aggregates only. The action feed of the REST snapshot is
// left out (get_realtime returns counts and top lists; action-level data needs visits:read).
type RealtimeOutput struct {
	GeneratedAt  time.Time                 `json:"generated_at"`
	LastEventAt  *time.Time                `json:"last_event_at"`
	VisitorsNow  uint64                    `json:"visitors_now"`
	VisitsNow    uint64                    `json:"visits_now"`
	Minutes      []semantic.RealtimeMinute `json:"minutes"`
	TopPages     []semantic.RealtimeRow    `json:"top_pages"`
	TopChannels  []semantic.RealtimeRow    `json:"top_channels"`
	TopCountries []semantic.RealtimeRow    `json:"top_countries"`
}

const realtimeDescription = `What is happening on a site right now (not for historical periods; use query for those).

Returns:
- visitors_now / visits_now: distinct visitors and visits with an action in the last 5 minutes.
- minutes: pageviews per minute for the last 30 minutes, oldest first (UTC minute starts, zero-filled; the last minute is still running).
- top_pages / top_channels / top_countries: top 10 page paths, channels and countries (ISO 3166-1 alpha-2, "" = unknown) by visitors in the last 5 minutes (channel "" = direct / none).
- generated_at, last_event_at (latest event in the last 30 minutes, null if none).
Snapshots are at most 5 seconds old.` + untrustedNote

// addRealtime registers get_realtime when a realtime source is configured.
func (t tools) addRealtime(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Realtime == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_realtime", Title: "Get realtime activity", Annotations: ann, Description: realtimeDescription,
	}, t.getRealtime)
}

func (t tools) getRealtime(ctx context.Context, req *mcp.CallToolRequest, in RealtimeInput) (*mcp.CallToolResult, RealtimeOutput, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, RealtimeOutput{}, err
	}
	s, err := t.o.Realtime.Realtime(ctx, list[0].OrgID, in.SiteID)
	if errors.Is(err, querylimit.ErrBusy) {
		return nil, RealtimeOutput{}, err
	}
	if err != nil {
		slog.ErrorContext(ctx, "realtime snapshot", "err", err)
		return nil, RealtimeOutput{}, errors.New("realtime snapshot failed")
	}
	out := RealtimeOutput{
		GeneratedAt: s.GeneratedAt, LastEventAt: s.LastEventAt, VisitorsNow: s.VisitorsNow, VisitsNow: s.VisitsNow,
		Minutes: s.Minutes, TopPages: cleanRows(s.TopPages), TopChannels: cleanRows(s.TopChannels), TopCountries: cleanRows(s.TopCountries),
	}
	res, err := untrustedResult(out, []string{"top_pages", "top_channels", "top_countries"})
	return res, out, err
}

// cleanRows copies rows with cleaned values (the snapshot is shared with REST and must not be modified).
func cleanRows(in []semantic.RealtimeRow) []semantic.RealtimeRow {
	out := make([]semantic.RealtimeRow, len(in))
	for i, r := range in {
		out[i] = semantic.RealtimeRow{Value: clean(r.Value), Visitors: r.Visitors}
	}
	return out
}
