package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// SegmentStore reads and writes saved segments. Errors are sites.ErrSegmentNotFound, sites.ErrSegmentExists and
// sites.ErrInvalidSegment.
type SegmentStore interface {
	ListSegments(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Segment, error)
	GetSegment(ctx context.Context, orgID uint32, id int64) (sites.Segment, error)
	CreateSegment(ctx context.Context, s sites.Segment) (sites.Segment, error)
	UpdateSegment(ctx context.Context, s sites.Segment) (sites.Segment, error)
	DeleteSegment(ctx context.Context, orgID uint32, id int64) error
}

// Segment is a saved segment with what the caller may do with it.
type Segment struct {
	sites.Segment
	Mine     bool `json:"mine" doc:"You created the segment."`
	Editable bool `json:"editable" doc:"You may change or delete it: your own private segment, or a shared one with segments:write."`
}

// SegmentFields are the writable fields of a new segment.
type SegmentFields struct {
	SiteID      uint32 `json:"site_id" doc:"The site the segment is saved from; its organization owns the segment."`
	AllSites    bool   `json:"all_sites,omitempty" doc:"Offer the segment on every site of the organization instead of only site_id."`
	Name        string `json:"name" minLength:"1" maxLength:"100" doc:"Display name, unique among the organization's shared segments and among your private ones."`
	Description string `json:"description,omitempty" maxLength:"500"`
	Filter      string `json:"filter" minLength:"1" maxLength:"4000" doc:"Matomo segment syntax (the web UI's f URL parameter), e.g. country==DE,country==AT;device_type==mobile."`
	Visibility  string `json:"visibility" enum:"private,org" doc:"private: only you; org: everyone who can read the site (needs segments:write)."`
}

// SegmentPatch changes some fields of a segment; omitted fields stay as they are.
type SegmentPatch struct {
	Name        *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Description *string `json:"description,omitempty" maxLength:"500"`
	Filter      *string `json:"filter,omitempty" minLength:"1" maxLength:"4000"`
	Visibility  *string `json:"visibility,omitempty" enum:"private,org" doc:"Share (org) or unshare (private, back to its creator); needs segments:write."`
}

// SegmentsInput is the request of listSegments.
type SegmentsInput struct {
	SiteID uint32 `query:"site_id" required:"true" doc:"The website, app or group (site id): lists its segments and the organization's segments for all of them."`
}

// SegmentsOutput is the response of listSegments.
type SegmentsOutput struct {
	Body struct {
		Segments []Segment `json:"segments" nullable:"false"`
	}
}

// SegmentOutput is the response of createSegment and updateSegment.
type SegmentOutput struct {
	Body Segment
}

// SegmentInput addresses one segment.
type SegmentInput struct {
	ID int64 `path:"id" doc:"Segment id"`
}

// SegmentPatchInput is the request of updateSegment.
type SegmentPatchInput struct {
	SegmentInput
	Body SegmentPatch
}

// SegmentCreateInput is the request of createSegment.
type SegmentCreateInput struct {
	Body SegmentFields
}

const segmentsDescription = "Segments are saved filters in the Matomo segment syntax, applied at query time (retroactive). " +
	"Private segments are visible to their creator only; shared (org) segments to everyone who can read the site and " +
	"are changed with segments:write. Another user's private segment answers 404."

// SegmentOwner is the creator identity of p for private segments; zero for credentials without one.
func SegmentOwner(p authz.Principal) sites.Owner {
	switch p.Kind {
	case authz.KindUser:
		return sites.Owner{UserID: p.UserID}
	case authz.KindServiceAccount:
		return sites.Owner{ServiceAccountID: p.ServiceAccountID}
	}
	return sites.Owner{}
}

func registerSegments(api huma.API, h *handlers) {
	o := h.o
	need := func() error {
		if o.Segments == nil {
			return huma.Error503ServiceUnavailable("segments are not available")
		}
		return nil
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "listSegments", Method: http.MethodGet, Path: "/api/v1/segments",
		Summary: "List the segments of a site", Description: "Shared segments and your private ones, by name. " + segmentsDescription,
		Tags: []string{"segments"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SegmentsInput) (*SegmentsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.SiteID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		list, err := o.Segments.ListSegments(ctx, s.OrgID, s.ID, SegmentOwner(p))
		if err != nil {
			return nil, segmentError(ctx, err)
		}
		out := &SegmentsOutput{}
		out.Body.Segments = make([]Segment, len(list))
		for i, seg := range list {
			out.Body.Segments[i] = h.segmentView(p, seg, s)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createSegment", Method: http.MethodPost, Path: "/api/v1/segments", DefaultStatus: http.StatusCreated,
		Summary: "Save a segment", Description: segmentsDescription, Tags: []string{"segments"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SegmentCreateInput) (*SegmentOutput, error) {
		b := in.Body
		p, s, err := h.site(ctx, authz.StatsRead, b.SiteID)
		if err == nil {
			err = need()
		}
		if err != nil {
			return nil, err
		}
		seg := sites.Segment{OrgID: s.OrgID, SiteID: &s.ID, Name: b.Name, Description: b.Description, Filter: b.Filter,
			Visibility: b.Visibility, Owner: SegmentOwner(p)}
		if b.AllSites {
			seg.SiteID = nil
		}
		if seg.Visibility == sites.SegmentPrivate && seg.Owner == (sites.Owner{}) {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, "this credential has no user or service account to own a private segment")
		}
		if seg.Visibility == sites.SegmentOrg {
			if err := h.requireShared(ctx, p, seg, s); err != nil {
				return nil, err
			}
		}
		if err := h.checkFilter(seg.Filter); err != nil {
			return nil, err
		}
		if seg, err = o.Segments.CreateSegment(ctx, seg); err != nil {
			return nil, segmentError(ctx, err)
		}
		h.auditSegment(ctx, s, "segment.created", seg)
		return &SegmentOutput{Body: h.segmentView(p, seg, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateSegment", Method: http.MethodPatch, Path: "/api/v1/segments/{id}",
		Summary: "Rename, change, share or unshare a segment", Description: "Omitted fields stay as they are. " + segmentsDescription,
		Tags: []string{"segments"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SegmentPatchInput) (*SegmentOutput, error) {
		p, seg, s, err := h.editableSegment(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		b := in.Body
		set(&seg.Name, b.Name)
		set(&seg.Description, b.Description)
		set(&seg.Filter, b.Filter)
		if b.Visibility != nil && *b.Visibility != seg.Visibility {
			seg.Visibility = *b.Visibility
			if err := h.requireShared(ctx, p, seg, s); err != nil { // sharing and unsharing both act on shared state
				return nil, err
			}
		}
		if b.Filter != nil {
			if err := h.checkFilter(seg.Filter); err != nil {
				return nil, err
			}
		}
		if seg, err = o.Segments.UpdateSegment(ctx, seg); err != nil {
			return nil, segmentError(ctx, err)
		}
		h.auditSegment(ctx, s, "segment.updated", seg)
		return &SegmentOutput{Body: h.segmentView(p, seg, s)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteSegment", Method: http.MethodDelete, Path: "/api/v1/segments/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a segment", Description: segmentsDescription, Tags: []string{"segments"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SegmentInput) (*struct{}, error) {
		_, seg, s, err := h.editableSegment(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if err := o.Segments.DeleteSegment(ctx, seg.OrgID, seg.ID); err != nil {
			return nil, segmentError(ctx, err)
		}
		h.auditSegment(ctx, s, "segment.deleted", seg)
		return nil, nil
	})
}

// auditSegment records a segment change; s is its site, zero for an all-sites segment that was not just created.
func (h *handlers) auditSegment(ctx context.Context, s sites.Site, action string, seg sites.Segment) {
	h.audit(ctx, audit.Event{OrgID: seg.OrgID, SiteID: s.ID, Action: action, TargetType: "segment", TargetID: itoa(seg.ID),
		Details: map[string]any{"name": seg.Name, "visibility": seg.Visibility, "all_sites": seg.SiteID == nil}})
}

// segmentResource is what a segment's permissions are checked on: its site, or the org for all-sites segments.
func segmentResource(seg sites.Segment, s sites.Site) authz.Resource {
	if seg.SiteID == nil {
		return authz.Org(seg.OrgID)
	}
	return authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)
}

func (h *handlers) segmentView(p authz.Principal, seg sites.Segment, s sites.Site) Segment {
	mine := seg.OwnedBy(SegmentOwner(p))
	editable := mine && seg.Visibility == sites.SegmentPrivate
	if seg.Visibility == sites.SegmentOrg {
		r := segmentResource(seg, s)
		editable = authz.Decide(p, authz.SegmentsWrite, r).Allowed() && (r.SiteID != 0 || p.Cred.SiteIDs == nil)
	}
	return Segment{Segment: seg, Mine: mine, Editable: editable}
}

// requireShared authorizes segments:write for a shared segment (or a visibility change). All-sites segments
// need it on the org, so credentials restricted to some sites cannot change them.
func (h *handlers) requireShared(ctx context.Context, p authz.Principal, seg sites.Segment, s sites.Site) error {
	r := segmentResource(seg, s)
	if r.SiteID == 0 && p.Cred.SiteIDs != nil {
		return problem(http.StatusForbidden, authz.ReasonRole, "a credential restricted to some sites cannot change all-sites shared segments")
	}
	_, err := h.require(ctx, authz.SegmentsWrite, r)
	return err
}

// editableSegment loads a segment the caller may change. Unknown segments, other orgs' segments, other users'
// private segments and segments of sites the caller cannot read are the same 404; a visible shared segment
// without segments:write is 403.
func (h *handlers) editableSegment(ctx context.Context, id int64) (authz.Principal, sites.Segment, sites.Site, error) {
	p, err := principal(ctx)
	if err == nil && h.o.Segments == nil {
		err = huma.Error503ServiceUnavailable("segments are not available")
	}
	if err != nil {
		return p, sites.Segment{}, sites.Site{}, err
	}
	notFound := errNotFound("segment")
	seg, err := h.o.Segments.GetSegment(ctx, authz.Tenant(ctx), id) // the org the request is scoped to (pathOrg)
	if err != nil {
		if errors.Is(err, sites.ErrSegmentNotFound) {
			return p, seg, sites.Site{}, notFound
		}
		return p, seg, sites.Site{}, segmentError(ctx, err)
	}
	if seg.Visibility == sites.SegmentPrivate && !seg.OwnedBy(SegmentOwner(p)) {
		return p, seg, sites.Site{}, notFound
	}
	var s sites.Site
	var d authz.Decision
	if seg.SiteID == nil {
		d = authz.Decide(p, authz.OrgRead, authz.Org(seg.OrgID))
	} else {
		list, err := h.o.Sites.SitesByIDs(ctx, []uint32{*seg.SiteID})
		if err != nil {
			slog.ErrorContext(ctx, "load site", "err", err)
			return p, seg, s, huma.Error500InternalServerError("could not check site access")
		}
		if len(list) == 0 {
			return p, seg, s, notFound
		}
		s = list[0]
		d = authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))
	}
	switch d.Outcome {
	case authz.Allow:
	case authz.NotFound, authz.Forbidden: // a 403 here would confirm the segment exists
		return p, seg, s, notFound
	default:
		return p, seg, s, decisionError(d)
	}
	if seg.Visibility == sites.SegmentOrg {
		if err := h.requireShared(ctx, p, seg, s); err != nil {
			return p, seg, s, err
		}
	}
	return p, seg, s, nil
}

// checkFilter validates a segment string with the semantic layer's parser (the same grammar as the web UI).
func (h *handlers) checkFilter(filter string) error {
	if _, err := h.o.Catalog.ParseSegment(filter); err != nil {
		return huma.Error422UnprocessableEntity("filter: " + strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
	}
	return nil
}

// segmentError maps store errors to problem responses.
func segmentError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sites.ErrSegmentNotFound):
		return errNotFound("segment")
	case errors.Is(err, sites.ErrSegmentExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, sites.ErrInvalidSegment), errors.Is(err, semantic.ErrInvalidQuery):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	slog.ErrorContext(ctx, "segment store", "err", err)
	return huma.Error500InternalServerError("segment operation failed")
}
