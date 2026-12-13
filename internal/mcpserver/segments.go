package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// SegmentStore reads saved segments.
type SegmentStore interface {
	ListSegments(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Segment, error)
	GetSegment(ctx context.Context, id int64) (sites.Segment, error)
}

// QueryInput is the argument of query: a semantic query plus an optional saved segment.
type QueryInput struct {
	semantic.Query
	SegmentID int64 `json:"segment_id,omitempty" jsonschema:"Optional id of a saved segment from list_segments; its filters are ANDed with filters."`
}

// SegmentsInput is the argument of list_segments.
type SegmentsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// Segment is a saved segment with its filter string parsed into query filters.
type Segment struct {
	sites.Segment
	Filters []semantic.Filter `json:"filters"`
}

// SegmentsOutput is the result of list_segments.
type SegmentsOutput struct {
	Segments []Segment `json:"segments"`
}

const segmentsDescription = `List the saved segments of a site: id, name, description, visibility (org = shared, private = yours), site_id (null = every site of the organization), the filter string in Matomo segment syntax and the same as query filters.

Pass segment_id to query to apply a segment; segments are applied at query time, so they cover the whole history.`

// addSegments registers list_segments when a segment store is configured.
func (t tools) addSegments(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Segments == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_segments", Title: "List segments", Annotations: ann, Description: segmentsDescription,
	}, t.listSegments)
}

func (t tools) listSegments(ctx context.Context, req *mcp.CallToolRequest, in SegmentsInput) (*mcp.CallToolResult, SegmentsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, SegmentsOutput{}, err
	}
	segs, err := t.o.Segments.ListSegments(ctx, list[0].OrgID, in.SiteID, api.SegmentOwner(p))
	if err != nil {
		slog.ErrorContext(ctx, "list segments", "err", err)
		return nil, SegmentsOutput{}, errors.New("could not list segments")
	}
	out := SegmentsOutput{Segments: make([]Segment, 0, len(segs))}
	for _, s := range segs {
		f, err := t.o.Catalog.ParseSegment(s.Filter)
		if err != nil {
			continue // stored before a dimension was removed; query would reject it too
		}
		out.Segments = append(out.Segments, Segment{Segment: s, Filters: f})
	}
	return nil, out, nil
}

// segmentFilters resolves a saved segment for a query on the (already authorized) sites list: it must belong to
// their org, be shared or the caller's own, and be an all-sites segment or one of a queried site. Anything else
// reads as not found.
func (t tools) segmentFilters(ctx context.Context, p authz.Principal, list []sites.Site, id int64) ([]semantic.Filter, error) {
	notFound := errors.New("segment " + strconv.FormatInt(id, 10) + " not found; call list_segments")
	if t.o.Segments == nil {
		return nil, notFound
	}
	s, err := t.o.Segments.GetSegment(ctx, id)
	switch {
	case errors.Is(err, sites.ErrSegmentNotFound):
		return nil, notFound
	case err != nil:
		slog.ErrorContext(ctx, "get segment", "err", err)
		return nil, errors.New("could not load segment")
	}
	inQuery := s.SiteID == nil || slices.ContainsFunc(list, func(x sites.Site) bool { return x.ID == *s.SiteID })
	if s.OrgID != list[0].OrgID || !inQuery || (s.Visibility != sites.SegmentOrg && !s.OwnedBy(api.SegmentOwner(p))) {
		return nil, notFound
	}
	return t.o.Catalog.ParseSegment(s.Filter)
}
