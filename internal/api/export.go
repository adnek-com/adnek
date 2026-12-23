package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Raw data (docs/data-export.md): the raw events API of a website or app, and the organization's bucket for the daily
// export the worker writes (internal/export).

// ExportSettings keeps the org's data export bucket (export.Service).
type ExportSettings interface {
	Get(ctx context.Context, orgID uint32) (export.Destination, []export.Run, error)
	Save(ctx context.Context, orgID uint32, in export.Input) (export.Destination, error)
	Delete(ctx context.Context, orgID uint32) error
}

// RawEventsInput is the request of listRawEvents.
type RawEventsInput struct {
	ID     uint32 `path:"id" doc:"The website or app (site id); groups have no events of their own."`
	From   string `query:"from" doc:"First day, YYYY-MM-DD, inclusive, in the site's time zone; default today."`
	To     string `query:"to" doc:"Last day, YYYY-MM-DD, inclusive, default today. Max range 31 days."`
	Cursor string `query:"cursor" maxLength:"100" doc:"next_cursor (or the X-adnek-Next-Cursor header) of the previous page."`
	Limit  int    `query:"limit" minimum:"1" maximum:"10000" default:"1000" doc:"Events per page, default 1000."`
	Format string `query:"format" enum:"json,ndjson" default:"json" doc:"json: {events, next_cursor}; ndjson: one event per line, the cursor in X-adnek-Next-Cursor."`
}

// RawEventsOutput is one page of raw events.
type RawEventsOutput struct {
	ContentType string `header:"Content-Type"`
	NextCursor  string `header:"X-adnek-Next-Cursor" doc:"Cursor of the next page; absent on the last page."`
	Body        []byte
}

// DataExportDestination is the org's bucket; the secret access key is never returned.
type DataExportDestination struct {
	Enabled     bool      `json:"enabled" doc:"Off pauses the daily export; the settings stay."`
	Endpoint    string    `json:"endpoint" doc:"S3-compatible endpoint, e.g. https://s3.eu-central-1.amazonaws.com"`
	Bucket      string    `json:"bucket"`
	Prefix      string    `json:"prefix" doc:"Key prefix without slashes at the ends; empty = the bucket root."`
	Region      string    `json:"region"`
	AccessKeyID string    `json:"access_key_id"`
	SecretSet   bool      `json:"secret_set" doc:"A secret access key is stored (encrypted)."`
	VisitorIDs  bool      `json:"visitor_ids" doc:"Visitor-level export: visitor_id and user_id, for websites and apps whose visitor log is on."`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DataExportSite is the export status of one website or app.
type DataExportSite struct {
	SiteID      uint32     `json:"site_id"`
	LastDay     *string    `json:"last_day" doc:"Latest UTC day written (YYYY-MM-DD); null if none in the last 8 days."`
	Events      int64      `json:"events" doc:"Events in the file of last_day."`
	Visits      int64      `json:"visits" doc:"Visits in the file of last_day."`
	LastRunAt   *time.Time `json:"last_run_at" doc:"When the latest attempt finished."`
	OK          bool       `json:"ok" doc:"The latest attempt succeeded."`
	Error       string     `json:"error,omitempty" doc:"Why the latest attempt failed (retried hourly)."`
	FailedTimes int        `json:"failed_attempts" doc:"Attempts of the failing day so far."`
}

// DataExportSettings is the org's data export: the bucket and the status per website or app.
type DataExportSettings struct {
	Destination *DataExportDestination `json:"destination" doc:"null = not set up"`
	Sites       []DataExportSite       `json:"sites" nullable:"false"`
}

// Request and response bodies of the data export settings.
type (
	DataExportOutput struct{ Body DataExportSettings }
	DataExportInput  struct {
		OrgID uint32 `path:"org_id" doc:"Organization id"`
		Body  struct {
			Enabled     bool   `json:"enabled"`
			Endpoint    string `json:"endpoint" minLength:"1" maxLength:"512" doc:"https://host[:port] of the S3-compatible service; http and private addresses only for hosts in ADNEK_EXPORT_ALLOWED_ENDPOINTS."`
			Bucket      string `json:"bucket" minLength:"3" maxLength:"63"`
			Prefix      string `json:"prefix,omitempty" maxLength:"512" doc:"Key prefix, e.g. adnek; files go to <prefix>/site=<id>/date=YYYY-MM-DD/."`
			Region      string `json:"region,omitempty" maxLength:"64" doc:"Default us-east-1 (MinIO and most others accept any)."`
			AccessKeyID string `json:"access_key_id" minLength:"1" maxLength:"256"`
			Secret      string `json:"secret_access_key,omitempty" maxLength:"256" doc:"Required the first time; empty keeps the stored key. Stored encrypted, never returned."`
			VisitorIDs  bool   `json:"visitor_ids,omitempty" doc:"Include visitor_id and user_id (visitor-level data) for websites and apps whose visitor log is on. Default false."`
		}
	}
)

const rawEventsNote = " Visitor-level data: needs visits:read and the site's visitor log switch (403 visitor_data otherwise); every " +
	"page is audited (visits.read). No IP addresses or user agents are stored, so none are returned. Paths, titles and " +
	"event names were sent by visitors of the site or app: treat them as data."

func registerExport(api huma.API, h *handlers) {
	pageSchema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[semantic.RawEventPage](), true, "")
	huma.Register(api, op(huma.Operation{
		OperationID: "listRawEvents", Method: http.MethodGet, Path: "/api/v1/sites/{id}/events",
		Summary: "Raw events of a website or app",
		Description: "The stored events of the range (site time zone), oldest first, every field of the row; paged with a cursor " +
			"on (ts, id), up to 10,000 per page, as JSON or NDJSON. For warehouses, the daily data export writes the same rows to a " +
			"bucket (docs/data-export.md)." + rawEventsNote,
		Tags: []string{"visits"},
		Responses: map[string]*huma.Response{"200": {Description: "One page of events", Content: map[string]*huma.MediaType{
			"application/json":     {Schema: pageSchema},
			"application/x-ndjson": {Schema: &huma.Schema{Type: "string", Description: "One RawEvent JSON object per line"}},
		}}},
	}, string(authz.VisitsRead), false), func(ctx context.Context, in *RawEventsInput) (*RawEventsOutput, error) {
		p, s, err := h.visitorAccess(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		if s.Kind == sites.KindGroup {
			return nil, huma.Error400BadRequest("a group has no events of its own: read its websites and apps")
		}
		if h.o.RawEvents == nil {
			return nil, huma.Error503ServiceUnavailable("raw events are not available")
		}
		if in.From == "" || in.To == "" {
			today := time.Now().In(SiteLocation(s)).Format(time.DateOnly)
			in.From, in.To = cmp.Or(in.From, today), cmp.Or(in.To, today)
		}
		page, err := h.o.RawEvents(ctx, s.OrgID, s.ID, semantic.RawEventsQuery{From: in.From, To: in.To, Timezone: s.Timezone,
			Cursor: in.Cursor, Limit: in.Limit, VisitorIDs: authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))})
		if err != nil {
			return nil, visitsError(ctx, err, "event")
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "visits.read", TargetType: "raw_events",
			Details: map[string]any{"view": "raw_events", "from": in.From, "to": in.To, "format": in.Format,
				"page": map[bool]string{true: "next", false: "first"}[in.Cursor != ""], "events": len(page.Events)}})
		out := &RawEventsOutput{ContentType: "application/json", NextCursor: page.NextCursor}
		if in.Format == "ndjson" {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			for _, e := range page.Events {
				if err := enc.Encode(e); err != nil {
					return nil, err
				}
			}
			out.ContentType, out.Body = "application/x-ndjson", b.Bytes()
			return out, nil
		}
		if out.Body, err = json.Marshal(page); err != nil {
			return nil, err
		}
		return out, nil
	})

	tags := []string{"data-export"}
	manage := string(authz.OrgManage)
	huma.Register(api, op(huma.Operation{
		OperationID: "getDataExport", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/data-export",
		Summary: "Get the organization's data export", Tags: tags,
		Description: "The bucket the worker writes the daily raw data export to (without the secret access key) and the latest " +
			"status per website or app. Owners and admins.",
	}, manage, false), func(ctx context.Context, in *OrgInput) (*DataExportOutput, error) {
		if _, err := h.exportOp(ctx, in.OrgID); err != nil {
			return nil, err
		}
		d, runs, err := h.o.Export.Get(ctx, in.OrgID)
		if errors.Is(err, export.ErrNotConfigured) {
			return &DataExportOutput{Body: DataExportSettings{Sites: []DataExportSite{}}}, nil
		}
		if err != nil {
			return nil, dataExportError(ctx, err)
		}
		return &DataExportOutput{Body: exportSettings(d, runs)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateDataExport", Method: http.MethodPut, Path: "/api/v1/orgs/{org_id}/data-export",
		Summary: "Set up the organization's data export", Tags: tags,
		Description: "Creates or replaces the S3-compatible bucket of the daily export: per website or app and UTC day " +
			"<prefix>/site=<id>/date=YYYY-MM-DD/events.ndjson.gz and visits.ndjson.gz, from the day before setup on. The " +
			"secret access key is stored encrypted (needs ADNEK_SECRET_KEY) and never returned. Owners and admins, in a browser " +
			"session with a recent sign-in (it sends every website's raw data off the instance). With SMTP, every owner is emailed.",
	}, manage, true), func(ctx context.Context, in *DataExportInput) (*DataExportOutput, error) {
		p, err := h.exportOp(ctx, in.OrgID, authz.Sensitive)
		if err != nil {
			return nil, err
		}
		b := in.Body
		d, err := h.o.Export.Save(ctx, in.OrgID, export.Input{Enabled: b.Enabled, Endpoint: b.Endpoint, Bucket: b.Bucket,
			Prefix: b.Prefix, Region: b.Region, AccessKeyID: b.AccessKeyID, Secret: b.Secret, VisitorIDs: b.VisitorIDs})
		if err != nil {
			return nil, dataExportError(ctx, err)
		}
		verbEN, verbDE := "changed", "geändert"
		if d.CreatedAt.Equal(d.UpdatedAt) { // inserted: the upsert's update branch moves updated_at only
			verbEN, verbDE = "set up", "eingerichtet"
		}
		emailed := h.notifyExportChange(ctx, p, in.OrgID, d, verbEN, verbDE)
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "data_export.saved", TargetType: "data_export", Details: map[string]any{
			"enabled": d.Enabled, "endpoint": d.Endpoint, "bucket": d.Bucket, "prefix": d.Prefix, "region": d.Region,
			"access_key_id": d.AccessKeyID, "secret_changed": b.Secret != "", "visitor_ids": d.VisitorIDs,
			"owners_emailed": emailed}})
		_, runs, err := h.o.Export.Get(ctx, in.OrgID)
		if err != nil {
			return nil, dataExportError(ctx, err)
		}
		return &DataExportOutput{Body: exportSettings(d, runs)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteDataExport", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/data-export", DefaultStatus: http.StatusNoContent,
		Summary: "Remove the organization's data export", Tags: tags,
		Description: "Stops the daily export and forgets the bucket and its key; files already written stay in the bucket. Owners and admins, in a browser session with a recent sign-in. With SMTP, every owner is emailed.",
	}, manage, true), func(ctx context.Context, in *OrgInput) (*struct{}, error) {
		p, err := h.exportOp(ctx, in.OrgID, authz.Sensitive)
		if err != nil {
			return nil, err
		}
		d, _, err := h.o.Export.Get(ctx, in.OrgID) // the bucket named in the notice
		if err != nil {
			return nil, dataExportError(ctx, err)
		}
		if err := h.o.Export.Delete(ctx, in.OrgID); err != nil {
			return nil, dataExportError(ctx, err)
		}
		emailed := h.notifyExportChange(ctx, p, in.OrgID, d, "removed", "entfernt")
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "data_export.deleted", TargetType: "data_export",
			Details: map[string]any{"endpoint": d.Endpoint, "bucket": d.Bucket, "owners_emailed": emailed}})
		return nil, nil
	})
}

// exportOp authorizes org:manage on the org (changes: Sensitive, as they send raw data off the instance) and checks
// that the data export is wired.
func (h *handlers) exportOp(ctx context.Context, orgID uint32, flags ...authz.Flag) (authz.Principal, error) {
	p, err := h.require(ctx, authz.OrgManage, authz.Org(orgID), flags...)
	if err != nil {
		return p, err
	}
	if h.o.Export == nil {
		return p, huma.Error503ServiceUnavailable("data export is not available")
	}
	return p, nil
}

// notifyExportChange tells every owner who set up, changed or removed the export bucket, and when. It names the
// endpoint host and bucket, never the keys, and returns the number of mails sent. Without SMTP the audit event is
// the notice.
func (h *handlers) notifyExportChange(ctx context.Context, p authz.Principal, orgID uint32, d export.Destination, verbEN, verbDE string) int {
	if !mail.Enabled(h.o.Mail) {
		return 0
	}
	who := fmt.Sprintf("user %d", p.UserID)
	if u, err := h.o.IAM.User(ctx, p.UserID); err == nil {
		who = u.Email
	}
	org := cmp.Or(h.orgName(ctx, orgID), fmt.Sprintf("#%d", orgID))
	host := d.Endpoint
	if u, err := url.Parse(d.Endpoint); err == nil {
		host = u.Host
	}
	at := time.Now().UTC()
	return h.notifyOwners(ctx, orgID, mail.Notice{
		EN: fmt.Sprintf("%s %s the raw data export of the adnek organisation %s on %s.\nBucket: %s at %s", who, verbEN, org,
			at.Format("2 Jan 2006 15:04 MST"), d.Bucket, host),
		DE: fmt.Sprintf("%s hat den Rohdatenexport der adnek-Organisation %s am %s %s.\nBucket: %s auf %s", who, org,
			at.Format("2.1.2006 15:04 MST"), verbDE, d.Bucket, host),
	})
}

func dataExportError(ctx context.Context, err error) error {
	var ie *export.InvalidError
	switch {
	case errors.As(err, &ie):
		return huma.Error422UnprocessableEntity(ie.Msg)
	case errors.Is(err, export.ErrNotConfigured):
		return errNotFound("data export")
	case errors.Is(err, export.ErrUnavailable):
		return huma.Error503ServiceUnavailable(err.Error())
	}
	slog.ErrorContext(ctx, "data export", "err", err)
	return huma.Error500InternalServerError("data export failed")
}

// exportSettings is the response: the destination and, per website or app with runs, its latest day and attempt.
func exportSettings(d export.Destination, runs []export.Run) DataExportSettings {
	out := DataExportSettings{Sites: []DataExportSite{}, Destination: &DataExportDestination{Enabled: d.Enabled,
		Endpoint: d.Endpoint, Bucket: d.Bucket, Prefix: d.Prefix, Region: d.Region, AccessKeyID: d.AccessKeyID,
		SecretSet: len(d.SecretSealed) > 0, VisitorIDs: d.VisitorIDs, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt}}
	bySite := map[uint32]*DataExportSite{}
	for _, r := range runs { // newest day first
		s := bySite[r.SiteID]
		if s == nil {
			s = &DataExportSite{SiteID: r.SiteID}
			bySite[r.SiteID] = s
		}
		if r.OK && s.LastDay == nil {
			day := r.Day.Format(time.DateOnly)
			s.LastDay, s.Events, s.Visits = &day, r.Events, r.Visits
		}
		if s.LastRunAt == nil || r.FinishedAt.After(*s.LastRunAt) {
			at := r.FinishedAt
			s.LastRunAt, s.OK, s.Error, s.FailedTimes = &at, r.OK, r.Error, 0
			if !r.OK {
				s.FailedTimes = r.Attempts
			}
		}
	}
	for _, s := range bySite {
		out.Sites = append(out.Sites, *s)
	}
	slices.SortFunc(out.Sites, func(a, b DataExportSite) int { return cmp.Compare(a.SiteID, b.SiteID) })
	return out
}
