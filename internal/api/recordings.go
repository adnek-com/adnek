package api

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// RecordingLog lists session recordings and their metadata (semantic.VisitLog behind the query limit).
type RecordingLog interface {
	Recordings(ctx context.Context, orgID, siteID uint32, q semantic.RecordingsQuery) (*semantic.RecordingList, error)
	Recording(ctx context.Context, orgID, siteID uint32, id string) (*semantic.Recording, uint64, error)
}

// RecordingPlayer streams a recording's rrweb events (recordings.Service).
type RecordingPlayer interface {
	WriteEvents(ctx context.Context, w io.Writer, orgID, siteID uint32, id uuid.UUID) error
}

// RecordingsInput is the request of listRecordings.
type RecordingsInput struct {
	ID          uint32 `path:"id" doc:"The website (site id)"`
	From        string `query:"from" doc:"First day, YYYY-MM-DD, inclusive, in the site's time zone; default today."`
	To          string `query:"to" doc:"Last day, YYYY-MM-DD, inclusive, default today. Max range 366 days."`
	Filter      string `query:"filter" maxLength:"4000" doc:"Visit filters in segment syntax, e.g. country==DE;device_type==mobile (as for listVisits)."`
	SegmentID   int64  `query:"segment_id" doc:"A saved segment; its filters are ANDed with filter."`
	MinDuration int    `query:"min_duration" minimum:"0" doc:"Only recordings at least this many seconds long."`
	MinPages    int    `query:"min_pages" minimum:"0" doc:"Only recordings of at least this many distinct pages."`
	Cursor      string `query:"cursor" maxLength:"200" doc:"next_cursor of the previous page."`
	Limit       int    `query:"limit" minimum:"1" maximum:"100" default:"25" doc:"Recordings per page, default 25."`
}

// RecordingsOutput is the response of listRecordings.
type RecordingsOutput struct {
	Body *semantic.RecordingList
}

// RecordingInput is the request of getRecording and getRecordingEvents.
type RecordingInput struct {
	ID          uint32 `path:"id" doc:"The website (site id)"`
	RecordingID string `path:"recording_id" maxLength:"36" doc:"Recording id from listRecordings or a visit's recording_ids."`
}

// RecordingOutput is the response of getRecording.
type RecordingOutput struct {
	Body *semantic.Recording
}

const recordingsNote = " Session recordings are visitor-level data: they need visits:read and the site's visitor log switch " +
	"(403 visitor_data otherwise); every call is audited. Recordings exist only for visitors who consented, with every input " +
	"value masked (docs/tracking/recordings.md)."

func registerRecordings(api huma.API, h *handlers) {
	recent := &recentAudits{m: map[string]time.Time{}}
	site := func(ctx context.Context, id uint32) (authz.Principal, sites.Site, error) {
		p, s, err := h.visitorAccess(ctx, id)
		if err == nil && h.o.Recordings == nil {
			err = huma.Error503ServiceUnavailable("session recordings are not available")
		}
		return p, s, err
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listRecordings", Method: http.MethodGet, Path: "/api/v1/sites/{id}/recordings",
		Summary: "Session recordings of a website",
		Description: "The recordings that started in the range (site time zone), newest first: start, length, pages, size and the " +
			"visit they belong to (as in the visits log). Visit filters and segments select by the visit. Paged with next_cursor." + recordingsNote,
		Tags: []string{"recordings"},
	}, string(authz.VisitsRead), false), func(ctx context.Context, in *RecordingsInput) (*RecordingsOutput, error) {
		p, s, err := site(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		orgID := s.OrgID
		filters, err := h.o.Catalog.ParseSegment(in.Filter)
		if err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if in.SegmentID != 0 {
			seg, err := h.visitSegment(ctx, p, s, in.SegmentID)
			if err != nil {
				return nil, err
			}
			filters = append(filters, seg...)
		}
		if in.From == "" || in.To == "" {
			today := time.Now().In(SiteLocation(s)).Format(time.DateOnly)
			in.From, in.To = cmp.Or(in.From, today), cmp.Or(in.To, today)
		}
		res, err := h.o.Recordings.Recordings(ctx, orgID, in.ID, semantic.RecordingsQuery{
			From: in.From, To: in.To, Timezone: s.Timezone, Filters: filters, MinDuration: in.MinDuration, MinPages: in.MinPages,
			Cursor: in.Cursor, Limit: in.Limit,
		})
		if err != nil {
			return nil, visitsError(ctx, err, "recording")
		}
		key := fmt.Sprintf("rec|%d:%d:%d:%d|%d|%s|%s|%s|%d|%d|%d|%s|%d", p.Kind, p.UserID, p.ServiceAccountID, p.Cred.ID, in.ID,
			in.From, in.To, in.Filter, in.SegmentID, in.MinDuration, in.MinPages, in.Cursor, in.Limit)
		if recent.first(key, time.Now()) {
			h.audit(ctx, audit.Event{OrgID: orgID, SiteID: in.ID, Action: "visits.read", TargetType: "recordings",
				Details: map[string]any{"view": "list", "from": in.From, "to": in.To, "filters": len(filters),
					"recordings": len(res.Recordings)}})
		}
		return &RecordingsOutput{Body: res}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getRecording", Method: http.MethodGet, Path: "/api/v1/sites/{id}/recordings/{recording_id}",
		Summary:     "One session recording",
		Description: "A recording's metadata (start, length, pages in order, size) and its visit. The recorded events are served to the web UI's player only." + recordingsNote,
		Tags:        []string{"recordings"},
	}, string(authz.VisitsRead), false), func(ctx context.Context, in *RecordingInput) (*RecordingOutput, error) {
		_, s, err := site(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		orgID := s.OrgID
		res, vid, err := h.o.Recordings.Recording(ctx, orgID, in.ID, in.RecordingID)
		if err != nil {
			return nil, visitsError(ctx, err, "recording")
		}
		h.auditRecording(ctx, orgID, in.ID, vid, "recording")
		return &RecordingOutput{Body: res}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getRecordingEvents", Method: http.MethodGet, Path: "/api/v1/sites/{id}/recordings/{recording_id}/events",
		Summary: "The recorded events of a session recording",
		Description: "The rrweb events of a recording as one JSON array, for the web UI's player. Session only: API tokens and MCP " +
			"get metadata, never the recording itself." + recordingsNote,
		Tags: []string{"recordings"},
		Responses: map[string]*huma.Response{"200": {Description: "rrweb events",
			Content: map[string]*huma.MediaType{"application/json": {}}}},
	}, string(authz.VisitsRead), true), func(ctx context.Context, in *RecordingInput) (*huma.StreamResponse, error) {
		p, s, err := site(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		orgID := s.OrgID
		if p.Cred.Type != authz.CredSession || h.o.RecordingPlayer == nil {
			return nil, errNotFound("recording")
		}
		_, vid, err := h.o.Recordings.Recording(ctx, orgID, in.ID, in.RecordingID)
		if err != nil {
			return nil, visitsError(ctx, err, "recording")
		}
		id, _ := uuid.Parse(in.RecordingID) // valid: Recording found it
		h.auditRecording(ctx, orgID, in.ID, vid, "replay")
		return &huma.StreamResponse{Body: func(hctx huma.Context) {
			hctx.SetHeader("Content-Type", "application/json")
			hctx.SetHeader("Cache-Control", "private, no-store")
			if err := h.o.RecordingPlayer.WriteEvents(ctx, hctx.BodyWriter(), orgID, in.ID, id); err != nil {
				slog.WarnContext(ctx, "recording replay", "err", err)
			}
		}}, nil
	})
}

// auditRecording writes one visits.read event for a recording view; the visitor appears only as the HMAC of its id.
func (h *handlers) auditRecording(ctx context.Context, orgID, siteID uint32, vid uint64, view string) {
	target := ""
	if h.o.AuditIDs != nil && vid != 0 {
		target = h.o.AuditIDs.Hash(orgID, fmt.Sprintf("%016x", vid))
	}
	h.audit(ctx, audit.Event{OrgID: orgID, SiteID: siteID, Action: "visits.read", TargetType: "recording", TargetID: target,
		Details: map[string]any{"view": view}})
}
