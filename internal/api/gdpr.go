package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// GDPRSource finds data subjects and reads their data (semantic.VisitLog).
type GDPRSource interface {
	FindSubject(ctx context.Context, orgID, siteID uint32, q semantic.SubjectQuery) (*semantic.Subject, error)
	SubjectEvents(ctx context.Context, orgID, siteID uint32, sub *semantic.Subject) ([]semantic.SubjectEvent, []semantic.SubjectItem, error)
}

// VisitDeleter erases visits, exceptions that joined no visit (event ids) and the stack samples of visitors from the
// event store (storage/clickhouse).
type VisitDeleter interface {
	DeleteVisits(ctx context.Context, orgID, siteID uint32, sessionIDs []uint64, visitless []uuid.UUID, visitorIDs []uint64) error
}

// SubjectInput is the request of findDataSubject.
type SubjectInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body semantic.SubjectQuery
}

// SubjectOutput is the response of findDataSubject.
type SubjectOutput struct {
	Body *semantic.Subject
}

// SubjectExportInput is the request of exportDataSubject.
type SubjectExportInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body struct {
		semantic.SubjectQuery
		Format string `json:"format,omitempty" enum:"json,csv" default:"json" doc:"json: actions and ecommerce lines; csv: one row per action."`
	}
}

// SubjectExportOutput is the export file.
type SubjectExportOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	Body               []byte
}

// SubjectExport is the JSON export file.
type SubjectExport struct {
	SiteID     uint32                  `json:"site_id"`
	SiteDomain string                  `json:"site_domain"`
	ExportedAt time.Time               `json:"exported_at"`
	VisitCount int                     `json:"visit_count"`
	Events     []semantic.SubjectEvent `json:"events"`
	Items      []semantic.SubjectItem  `json:"ecommerce_items"`
}

// SubjectDeleteInput is the request of deleteDataSubject.
type SubjectDeleteInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body struct {
		semantic.SubjectQuery
		ExpectedVisits int `json:"expected_visits" minimum:"0" doc:"Typed confirmation: the number of visits the search showed (0 when it found only errors without a visit). The request fails if the identifier now matches a different number."`
	}
}

// SubjectDeleteOutput is the response of deleteDataSubject.
type SubjectDeleteOutput struct {
	Body struct {
		DeletedVisits int    `json:"deleted_visits"`
		DeletedEvents uint64 `json:"deleted_events"`
	}
}

const gdprNote = " Needs privacy:gdpr (owners and admins); never available to OAuth clients. Every call is audited (gdpr.*) " +
	"with pseudonymised identifiers only. IP addresses are never stored, so they cannot be searched. See docs/privacy-and-compliance.md."

func registerGDPR(api huma.API, h *handlers) {
	o := h.o
	load := func(ctx context.Context, siteID uint32, q semantic.SubjectQuery, flags ...authz.Flag) (sites.Site, *semantic.Subject, error) {
		s, err := h.siteOrTrashed(ctx, authz.PrivacyGDPR, siteID, flags...)
		if err != nil {
			return s, nil, err
		}
		if o.GDPR == nil {
			return s, nil, huma.Error503ServiceUnavailable("GDPR tools are not available")
		}
		sub, err := o.GDPR.FindSubject(ctx, s.OrgID, s.ID, q)
		switch {
		case errors.Is(err, semantic.ErrInvalidQuery):
			return s, nil, huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
		case err != nil:
			slog.ErrorContext(ctx, "gdpr search", "err", err)
			return s, nil, huma.Error500InternalServerError("search failed")
		}
		return s, sub, nil
	}
	// whole: export and delete need the complete set.
	whole := func(sub *semantic.Subject) error {
		if sub.Truncated {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("more than %d visits match: this identifier is not one person's, narrow it down", semantic.SubjectMaxVisits))
		}
		return nil
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "findDataSubject", Method: http.MethodPost, Path: "/api/v1/sites/{id}/gdpr/search",
		Summary: "Find a data subject's visits", Tags: []string{"privacy"},
		Description: "Finds the visits that match a visitor id, user id or dimension value, across all stored data of the site." + gdprNote,
	}, string(authz.PrivacyGDPR), false), func(ctx context.Context, in *SubjectInput) (*SubjectOutput, error) {
		s, sub, err := load(ctx, in.ID, in.Body)
		if err != nil {
			return nil, err
		}
		h.auditSubject(ctx, s, "gdpr.searched", in.Body, sub, nil)
		return &SubjectOutput{Body: sub}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "exportDataSubject", Method: http.MethodPost, Path: "/api/v1/sites/{id}/gdpr/export",
		Summary: "Export a data subject's data", Tags: []string{"privacy"},
		Description: "Every action and ecommerce line of the matching visits as a JSON or CSV file (Art. 15 and 20 GDPR)." + gdprNote,
	}, string(authz.PrivacyGDPR), false), func(ctx context.Context, in *SubjectExportInput) (*SubjectExportOutput, error) {
		s, sub, err := load(ctx, in.ID, in.Body.SubjectQuery)
		if err != nil {
			return nil, err
		}
		if err := whole(sub); err != nil {
			return nil, err
		}
		events, items, err := o.GDPR.SubjectEvents(ctx, s.OrgID, s.ID, sub)
		if err != nil {
			slog.ErrorContext(ctx, "gdpr export", "err", err)
			return nil, huma.Error500InternalServerError("export failed")
		}
		out := &SubjectExportOutput{ContentType: "application/json"}
		name := fmt.Sprintf("adnek-site-%d-data-subject-%s", s.ID, time.Now().UTC().Format("20060102-150405"))
		if in.Body.Format == "csv" {
			out.ContentType, name = "text/csv; charset=utf-8", name+".csv"
			out.Body, err = subjectCSV(events)
		} else {
			name += ".json"
			out.Body, err = json.MarshalIndent(SubjectExport{SiteID: s.ID, SiteDomain: s.Domain, ExportedAt: time.Now().UTC(),
				VisitCount: sub.VisitCount, Events: events, Items: items}, "", "  ")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("export failed")
		}
		out.ContentDisposition = `attachment; filename="` + name + `"`
		h.auditSubject(ctx, s, "gdpr.exported", in.Body.SubjectQuery, sub, map[string]any{"format": cmp.Or(in.Body.Format, "json"), "rows": len(events) + len(items)})
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteDataSubject", Method: http.MethodPost, Path: "/api/v1/sites/{id}/gdpr/delete",
		Summary: "Delete a data subject's data", Tags: []string{"privacy"},
		Description: "Erases the matching visits from every table (actions, visit rows, ecommerce lines; Art. 17 GDPR). Reports stop " +
			"counting them at once and the rows are physically removed in the background. Files the data export already wrote to " +
			"the organization's bucket are not changed; delete those yourself. Session only, step-up; " +
			"expected_visits must equal the current match count. Cannot be undone." + gdprNote,
	}, string(authz.PrivacyGDPR), true), func(ctx context.Context, in *SubjectDeleteInput) (*SubjectDeleteOutput, error) {
		s, sub, err := load(ctx, in.ID, in.Body.SubjectQuery, authz.Sensitive) // GDPR deletes need step-up
		if err != nil {
			return nil, err
		}
		if err := whole(sub); err != nil {
			return nil, err
		}
		if sub.VisitCount == 0 && sub.VisitlessErrors == 0 {
			return nil, huma.Error404NotFound("nothing matches this identifier")
		}
		if sub.VisitCount != in.Body.ExpectedVisits {
			return nil, huma.Error409Conflict(fmt.Sprintf("the identifier now matches %d visits, not %d: search again", sub.VisitCount, in.Body.ExpectedVisits))
		}
		if o.VisitDeleter == nil {
			return nil, huma.Error503ServiceUnavailable("deletion is not available")
		}
		err = o.VisitDeleter.DeleteVisits(context.WithoutCancel(ctx), s.OrgID, s.ID, sub.SessionIDs, sub.Visitless, sub.VisitorIDs) // a disconnect must not stop it halfway
		if err != nil {
			slog.ErrorContext(ctx, "gdpr delete", "org_id", s.OrgID, "site_id", s.ID, "err", err)
			h.auditSubject(ctx, s, "gdpr.deleted", in.Body.SubjectQuery, sub, map[string]any{"error": err.Error()})
			return nil, huma.Error500InternalServerError("deletion failed; it is safe to retry")
		}
		h.auditSubject(ctx, s, "gdpr.deleted", in.Body.SubjectQuery, sub, nil)
		out := &SubjectDeleteOutput{}
		out.Body.DeletedVisits, out.Body.DeletedEvents = sub.VisitCount, sub.EventCount
		return out, nil
	})
}

// siteOrTrashed is h.site that finds a site in the trash too (by its org, then the org's trash). The GDPR tools use
// it, so an erasure during the site's 30 days there is complete and restoring it cannot bring the erased data back,
// and so does deleteSite, which deletes a trashed site for good ("Delete permanently").
func (h *handlers) siteOrTrashed(ctx context.Context, perm authz.Permission, id uint32, flags ...authz.Flag) (sites.Site, error) {
	_, s, err := h.site(ctx, perm, id, flags...)
	var se huma.StatusError
	if err == nil || !errors.As(err, &se) || se.GetStatus() != http.StatusNotFound || h.o.ResourceOrgs == nil || h.o.SiteWriter == nil {
		return s, err
	}
	org, oerr := h.o.ResourceOrgs.ResourceOrg(ctx, "site", int64(id))
	if oerr != nil || org == 0 {
		return s, err
	}
	trash, terr := h.o.SiteWriter.TrashedSites(authz.WithTenant(ctx, org), org)
	if terr != nil {
		slog.ErrorContext(ctx, "load trashed sites", "err", terr)
		return s, huma.Error500InternalServerError("could not check site access")
	}
	for _, t := range trash {
		if t.ID != id {
			continue
		}
		ts := sites.Site{ID: t.ID, OrgID: t.OrgID, Name: t.Name, Domain: t.Domain, Kind: t.Kind}
		if _, rerr := h.require(ctx, perm, authz.Site(ts.OrgID, ts.ID, false), flags...); rerr != nil {
			var pe *Problem
			if !errors.As(rerr, &pe) { // the 404 of h.site, not a hint that the site exists
				return s, err
			}
			return ts, rerr
		}
		return ts, nil
	}
	return s, err
}

// auditSubject writes a gdpr.* event. Identifiers appear only as HMACs under the org audit key:
// the searched value and up to 20 visitor ids of the matching visits, so a later request can find these rows.
func (h *handlers) auditSubject(ctx context.Context, s sites.Site, action string, q semantic.SubjectQuery, sub *semantic.Subject, extra map[string]any) {
	d := map[string]any{"by": q.By, "visits": sub.VisitCount, "events": sub.EventCount}
	if q.Dimension != "" {
		d["dimension"] = q.Dimension
	}
	ev := audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: action, TargetType: "data_subject", Details: d}
	if h.o.AuditIDs != nil {
		ev.TargetID = h.o.AuditIDs.Hash(s.OrgID, q.By+":"+strings.TrimSpace(q.Value))
		var vs []string
		for _, v := range sub.VisitorIDs[:min(len(sub.VisitorIDs), 20)] {
			vs = append(vs, h.o.AuditIDs.Hash(s.OrgID, fmt.Sprintf("%016x", v)))
		}
		d["visitors"] = vs
	}
	for k, v := range extra {
		if k == "error" {
			ev.Outcome = audit.Failure
		}
		d[k] = v
	}
	h.audit(ctx, ev)
}

var subjectCSVHeader = []string{"visit_id", "ts", "type", "url", "title", "referrer", "name", "value", "props", "user_id", "consent",
	"channel", "utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content", "country", "region", "city", "device_type",
	"os", "browser", "browser_version", "screen", "language", "revenue", "order_id", "currency",
	"os_version", "device_model"}

// subjectCSV writes one row per action; props as a JSON object. Cells that a spreadsheet would run as a formula
// get a leading apostrophe (the values were sent by visitors of the site or app).
func subjectCSV(events []semantic.SubjectEvent) ([]byte, error) {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write(subjectCSVHeader)
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	for _, e := range events {
		props, _ := json.Marshal(e.Props)
		row := []string{e.VisitID, e.TS.Format(time.RFC3339Nano), e.Type, e.URL, e.Title, e.Referrer, e.Name, f(e.Value), string(props),
			e.UserID, strconv.FormatBool(e.Consent), e.Channel, e.UTMSource, e.UTMMedium, e.UTMCampaign, e.UTMTerm, e.UTMContent,
			e.Country, e.Region, e.City, e.DeviceType, e.OS, e.Browser, e.BrowserVersion, e.Screen, e.Language, f(e.Revenue), e.OrderID, e.Currency,
			e.OSVersion, e.DeviceModel}
		for i, c := range row {
			if _, err := strconv.ParseFloat(c, 64); err != nil { // numbers like -5 stay numbers
				row[i] = csvCell(c)
			}
		}
		_ = w.Write(row)
	}
	w.Flush()
	return b.Bytes(), w.Error()
}
