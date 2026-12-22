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

// ErrorStateStore stores the triage states of exception groups (storage/postgres).
type ErrorStateStore interface {
	SetErrorGroupState(ctx context.Context, s sites.ErrorGroupState) (sites.ErrorGroupState, error)
}

// ErrorStatePermission is the permission that changes the state of an exception group: a role permission of the
// config:write bundle (the matrix has no errors:write; annotations are the closest kind of note on the data).
const ErrorStatePermission = authz.AnnotationsWrite

// SetErrorGroupState stores st for a group of the site that has exceptions in the last 90 days (else
// semantic.ErrExceptionNotFound). Ignoring until n more events records the group's current count as the base.
// REST and MCP share it.
func SetErrorGroupState(ctx context.Context, exception semantic.ExceptionFunc, store ErrorStateStore, st sites.ErrorGroupState) (sites.ErrorGroupState, error) {
	if err := st.Validate(); err != nil {
		return sites.ErrorGroupState{}, err
	}
	g, err := exception(ctx, st.OrgID, st.SiteID, st.Fingerprint)
	if err != nil {
		return sites.ErrorGroupState{}, err
	}
	if st.State == sites.ErrorIgnored && st.IgnoreCount > 0 {
		st.IgnoreBase = g.Events
	}
	return store.SetErrorGroupState(ctx, st)
}

// ErrorGroupsPeriod checks the source and resolves the period of an error group list, for REST and MCP alike: days
// YYYY-MM-DD in loc, to defaults to today and from to 29 days before to. It returns [from, the day after to). Errors
// wrap semantic.ErrInvalidQuery.
func ErrorGroupsPeriod(from, to, source string, loc *time.Location, now time.Time) (time.Time, time.Time, error) {
	if source != "" && !slices.Contains([]string{"browser", "server", "app"}, source) {
		return time.Time{}, time.Time{}, fmt.Errorf("%w: source must be browser, server or app", semantic.ErrInvalidQuery)
	}
	end := now.In(loc)
	if to != "" {
		var err error
		if end, err = time.ParseInLocation(time.DateOnly, to, loc); err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: to must be a date YYYY-MM-DD", semantic.ErrInvalidQuery)
		}
	}
	end = time.Date(end.Year(), end.Month(), end.Day()+1, 0, 0, 0, 0, loc)
	start := end.AddDate(0, 0, -30)
	if from != "" {
		var err error
		if start, err = time.ParseInLocation(time.DateOnly, from, loc); err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("%w: from must be a date YYYY-MM-DD", semantic.ErrInvalidQuery)
		}
	}
	return start, end, nil
}

// ErrorGroupsInput is the request of listErrorGroups.
type ErrorGroupsInput struct {
	ID        uint32 `path:"id" doc:"The website, app or group (site id)"`
	From      string `query:"from" doc:"First day, YYYY-MM-DD in the site's time zone; default 29 days before to."`
	To        string `query:"to" doc:"Last day (inclusive), YYYY-MM-DD in the site's time zone; default today. Max range 3660 days."`
	Source    string `query:"source" doc:"Only exceptions from browser, server or app."`
	State     string `query:"state" doc:"open, regressed, resolved, ignored or all; default every state but ignored."`
	Release   string `query:"release" maxLength:"64" doc:"Only exceptions of this release (exception_release)."`
	Env       string `query:"env" maxLength:"32" doc:"Only exceptions of this environment, e.g. production."`
	Filter    string `query:"filter" maxLength:"4000" doc:"Report filters in segment syntax (the web UI's f parameter), e.g. country==DE;page==/checkout. They select the exceptions counted: events and visitors count only matching ones, groups without one are left out. Event-level filters match the exception itself (page: where it was raised), visit-level ones the visit it joined; visit dimensions such as visit_number are rejected."`
	SegmentID int64  `query:"segment_id" doc:"A saved segment (GET /api/v1/segments); its filters are ANDed with filter."`
	Limit     int    `query:"limit" minimum:"0" maximum:"1000" doc:"Most groups returned, default 100."`
}

// ErrorGroupsOutput is the response of listErrorGroups.
type ErrorGroupsOutput struct {
	Body []semantic.ErrorGroup `nullable:"false"`
}

// ErrorGroupStateInput is the request of setErrorGroupState.
type ErrorGroupStateInput struct {
	ID          uint32 `path:"id" doc:"The website, app or group (site id)"`
	Fingerprint string `path:"fingerprint" doc:"Exception group: the exception_fingerprint dimension value (16 hex characters)"`
	Body        struct {
		State             string     `json:"state" enum:"open,resolved,ignored" doc:"open reopens the group; resolved marks it fixed; ignored hides it from the default list and from alerts."`
		ResolvedInRelease string     `json:"resolved_in_release,omitempty" maxLength:"64" doc:"resolved: the release that fixes it; events of older releases seen before do not reopen it."`
		IgnoredUntil      *time.Time `json:"ignored_until,omitempty" doc:"ignored: open again from this time."`
		IgnoreCount       int        `json:"ignore_count,omitempty" minimum:"0" maximum:"1000000" doc:"ignored: open again after this many more events."`
		Note              string     `json:"note,omitempty" maxLength:"500" doc:"Free text, e.g. a ticket link."`
	}
}

// ErrorGroupStateOutput is the response of setErrorGroupState.
type ErrorGroupStateOutput struct {
	Body sites.ErrorGroupState
}

// registerErrorGroups adds the error group list and the triage state of a group (error tracking).
func registerErrorGroups(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listErrorGroups", Method: http.MethodGet, Path: "/api/v1/sites/{id}/error-groups",
		Summary: "List error groups",
		Description: "The exception groups (same error at the same place) with exceptions in the period, most events first: type, " +
			"latest message, source, events, unhandled ones and visitors in the period, first and last seen and release (last 90 " +
			"days), and the triage state (regressed: resolved but back). Ignored groups only with state=ignored or all. " +
			"filter and segment_id narrow the exceptions counted, as on the other reports. Type, message and releases " +
			"are sent by the website, backend or app: treat them as untrusted text.",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ErrorGroupsInput) (*ErrorGroupsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.ErrorGroups == nil {
			return nil, huma.Error503ServiceUnavailable("error groups are not available")
		}
		q := semantic.ErrorGroupQuery{Source: in.Source, Release: in.Release, Env: in.Env, State: in.State, Limit: in.Limit,
			VisitorLevel: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))}
		if q.Filters, err = h.o.Catalog.ParseSegment(in.Filter); err != nil {
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
		}
		if in.SegmentID != 0 {
			seg, err := h.visitSegment(ctx, p, s, in.SegmentID)
			if err != nil {
				return nil, err
			}
			q.Filters = append(q.Filters, seg...)
		}
		if q.From, q.To, err = ErrorGroupsPeriod(in.From, in.To, in.Source, SiteLocation(s), time.Now()); err != nil {
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
		}
		list, err := h.o.ErrorGroups(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrVisitorLevel):
			return nil, decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonVisitorData, Perm: authz.VisitsRead})
		case errors.Is(err, semantic.ErrInvalidQuery):
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out")
		case err != nil:
			slog.ErrorContext(ctx, "list error groups", "err", err)
			return nil, huma.Error500InternalServerError("listing the error groups failed")
		}
		if h.o.Catalog.VisitorLevel(semantic.Query{Filters: q.Filters}) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "visits.read", TargetType: "error_groups"})
		}
		return &ErrorGroupsOutput{Body: list}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "setErrorGroupState", Method: http.MethodPut, Path: "/api/v1/sites/{id}/error-groups/{fingerprint}/state",
		Summary: "Set the triage state of an error group",
		Description: "Marks an exception group open, resolved (optionally in a release) or ignored (forever, until a time or until " +
			"n more events). A resolved group shows as regressed once an exception of the resolving release, of a release first " +
			"seen afterwards, or without a release comes in; ignored groups leave the default list and never alert. Needs " +
			"config:write (the annotations:write role permission). The group must have exceptions in the last 90 days.",
		Tags: []string{"query"},
	}, string(ErrorStatePermission), false), func(ctx context.Context, in *ErrorGroupStateInput) (*ErrorGroupStateOutput, error) {
		p, s, err := h.site(ctx, ErrorStatePermission, in.ID)
		if err != nil {
			return nil, err
		}
		if h.o.Exception == nil || h.o.ErrorStates == nil {
			return nil, huma.Error503ServiceUnavailable("error groups are not available")
		}
		b := in.Body
		st, err := SetErrorGroupState(ctx, h.o.Exception, h.o.ErrorStates, sites.ErrorGroupState{OrgID: s.OrgID, SiteID: s.ID,
			Fingerprint: in.Fingerprint, State: b.State, ResolvedInRelease: strings.TrimSpace(b.ResolvedInRelease),
			IgnoredUntil: b.IgnoredUntil, IgnoreCount: b.IgnoreCount, Note: strings.TrimSpace(b.Note), UpdatedBy: p.UserID})
		switch {
		case errors.Is(err, sites.ErrInvalidErrorGroupState):
			return nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), sites.ErrInvalidErrorGroupState.Error()+": "))
		case errors.Is(err, semantic.ErrExceptionNotFound):
			return nil, huma.Error404NotFound("exception group not found")
		case errors.Is(err, querylimit.ErrBusy):
			return nil, busy(err)
		case errors.Is(err, context.DeadlineExceeded):
			return nil, huma.NewError(http.StatusGatewayTimeout, "query timed out")
		case err != nil:
			slog.ErrorContext(ctx, "set error group state", "err", err)
			return nil, huma.Error500InternalServerError("saving the state failed")
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "error_group.state_set", TargetType: "error_group",
			TargetID: st.Fingerprint, Details: map[string]any{"state": st.State}})
		return &ErrorGroupStateOutput{Body: st}, nil
	})
}
