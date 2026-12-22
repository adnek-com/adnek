package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/xlsx"
)

// Exports, PDF reports and event webhooks.

// exportMaxRows is the row cap of an export (the engine's maximum limit).
const exportMaxRows = 10000

var exportTypes = map[string]string{
	"csv":  "text/csv; charset=utf-8",
	"tsv":  "text/tab-separated-values; charset=utf-8",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
}

// ExportInput is the request of exportQuery: runQuery's body plus the format.
type ExportInput struct {
	Format string `query:"format" enum:"csv,tsv,xlsx" default:"csv" doc:"csv, tsv or xlsx."`
	Name   string `query:"name" maxLength:"120" doc:"File name without extension; default adnek-<from>-<to>."`
	Body   semantic.Query
}

// SitePDFInput is the request of exportSitePDF.
type SitePDFInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body notify.PDFRequest
}

// FileOutput is a downloaded file.
type FileOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	CacheControl       string `header:"Cache-Control"`
	Body               []byte
}

// EventWebhookFields are the fields of a new event webhook.
type EventWebhookFields struct {
	ChannelID int64    `json:"channel_id" minimum:"1" doc:"Notification channel of the organization (listNotificationChannels)."`
	Events    []string `json:"events" nullable:"false" minItems:"1" maxItems:"4" enum:"goal,order,refund,error_group" doc:"goal: goal reached (once per visit and goal); order: an ecommerce order (once per order id); refund: a refund booked against an order (once per order and refund id); error_group: an error group first seen or back after being resolved (never ignored groups)."`
	GoalIDs   []int64  `json:"goal_ids,omitempty" maxItems:"100" doc:"Only these goals of the site; omitted or empty = every goal."`
	Enabled   *bool    `json:"enabled,omitempty" doc:"Default true."`
}

// EventWebhookPatch changes some fields of an event webhook; omitted fields stay.
type EventWebhookPatch struct {
	ChannelID *int64    `json:"channel_id,omitempty" minimum:"1"`
	Events    *[]string `json:"events,omitempty" minItems:"1" maxItems:"4" enum:"goal,order,refund,error_group"`
	GoalIDs   *[]int64  `json:"goal_ids,omitempty" maxItems:"100"`
	Enabled   *bool     `json:"enabled,omitempty"`
}

// EventWebhookView is an event webhook with what the caller may do.
type EventWebhookView struct {
	notify.EventWebhook
	Editable bool `json:"editable" doc:"You hold alerts:write on the site."`
}

// EventWebhooksOutput is the response of listEventWebhooks.
type EventWebhooksOutput struct {
	Body struct {
		Webhooks []EventWebhookView `json:"webhooks" nullable:"false"`
	}
}

// EventWebhookOutput is the response of createEventWebhook and updateEventWebhook.
type EventWebhookOutput struct{ Body EventWebhookView }

// EventWebhookCreateInput is the request of createEventWebhook.
type EventWebhookCreateInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body EventWebhookFields
}

// EventWebhookInput addresses one event webhook of a site.
type EventWebhookInput struct {
	ID        uint32 `path:"id" doc:"The website, app or group (site id)"`
	WebhookID int64  `path:"webhookId" doc:"Event webhook id"`
}

// EventWebhookPatchInput is the request of updateEventWebhook.
type EventWebhookPatchInput struct {
	EventWebhookInput
	Body EventWebhookPatch
}

const webhooksDescription = "Event webhooks post to a notification channel (Slack, Teams or a signed webhook) when a goal " +
	"is reached (once per visit and goal), an ecommerce order comes in (once per order id), a refund is booked against an order " +
	"(once per order and refund id) or an error group is new or back after " +
	"being resolved (error_group, checked every 5 minutes; never ignored groups), at least once, with a stable " +
	"adnek-Delivery id per event (docs/api-and-mcp.md). Payloads carry no visitor ids. Reading needs stats:read on the site, " +
	"writing alerts:write."

func registerDistribution(api huma.API, h *handlers) {
	file := func(desc string, types ...string) map[string]*huma.Response {
		c := map[string]*huma.MediaType{}
		for _, t := range types {
			c[t] = &huma.MediaType{Schema: &huma.Schema{Type: "string", Format: "binary"}}
		}
		return map[string]*huma.Response{"200": {Description: desc, Content: c}}
	}

	huma.Register(api, op(huma.Operation{
		OperationID: "exportQuery", Method: http.MethodPost, Path: "/api/v1/query/export",
		Summary: "Export a semantic query as CSV, TSV or Excel",
		Description: "Runs the runQuery body and streams the whole result (at most 10,000 rows; X-adnek-Truncated: true when " +
			"cut) with a header row of display names. XLSX metric cells are numbers; CSV/TSV numbers are plain (. decimal). " +
			"Text cells starting with = + - @, tab or CR get a leading ' so spreadsheets do not run them as formulas.",
		Tags:      []string{"query"},
		Responses: file("The file", exportTypes["csv"], exportTypes["tsv"], exportTypes["xlsx"]),
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ExportInput) (*huma.StreamResponse, error) {
		scope, err := h.querySites(ctx, in.Body.SiteIDs)
		if err != nil {
			return nil, err
		}
		q := in.Body
		q.Limit, q.Totals = exportMaxRows, false
		q.CompareFrom, q.CompareTo = "", "" // a file holds one period
		res, err := h.o.Engine.Run(ctx, scope, q)
		if err != nil {
			return nil, exportError(ctx, err)
		}
		if h.o.Catalog.VisitorLevel(q) {
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "query",
				Details: map[string]any{"site_ids": scope.SiteIDs, "dimensions": q.Dimensions, "export": in.Format}})
		}
		header := h.columnNames(ctx, scope, res.Columns)
		name := FileStem(in.Name)
		if name == "" {
			name = "adnek-" + q.From + "-" + q.To
		}
		return &huma.StreamResponse{Body: func(hctx huma.Context) {
			hctx.SetHeader("Content-Type", exportTypes[in.Format])
			hctx.SetHeader("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.%s"`, name, in.Format))
			hctx.SetHeader("Cache-Control", "no-store")
			if len(res.Rows) >= exportMaxRows {
				hctx.SetHeader("X-adnek-Truncated", "true")
			}
			if err := WriteTable(hctx.BodyWriter(), in.Format, header, res); err != nil {
				slog.WarnContext(ctx, "export write", "err", err)
			}
		}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "exportSitePDF", Method: http.MethodPost, Path: "/api/v1/sites/{id}/report.pdf",
		Summary: "Render a PDF report of a site",
		Description: "A print-quality A4 PDF of key figures, charts over time and top lists for a period, each compared with " +
			"the same number of days before. Aggregate data only: visitor-level dimensions " +
			"and filters are refused.",
		Tags:      []string{"query"},
		Responses: file("The PDF", "application/pdf"),
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SitePDFInput) (*FileOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err == nil {
			err = h.groupReadable(ctx, s)
		}
		if err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		b, err := n.SitePDF(ctx, s, in.Body, h.requestLang(ctx))
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		stem := FileStem(in.Body.Title)
		if stem == "" {
			stem = "adnek-report"
		}
		return &FileOutput{ContentType: "application/pdf", CacheControl: "no-store",
			ContentDisposition: fmt.Sprintf(`attachment; filename="%s.pdf"`, stem), Body: b}, nil
	})

	registerEventWebhooks(api, h)
}

// exportError maps engine errors like runQuery.
func exportError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, semantic.ErrVisitorLevel):
		return decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonVisitorData, Perm: authz.VisitsRead})
	case errors.Is(err, semantic.ErrInvalidQuery):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, querylimit.ErrBusy):
		return busy(err)
	case errors.Is(err, context.DeadlineExceeded):
		return huma.NewError(http.StatusGatewayTimeout, "query timed out; narrow the range or add filters")
	}
	slog.ErrorContext(ctx, "export query", "err", err)
	return huma.Error500InternalServerError("query failed")
}

// columnNames are the display names of result columns: catalog names, goal names, a unit hint for percent and
// seconds; unknown ids stay as they are.
func (h *handlers) columnNames(ctx context.Context, scope semantic.Scope, cols []semantic.Column) []string {
	names := map[string]string{"date": "Date"}
	for _, d := range h.o.Catalog.Dimensions() {
		names[d.ID] = d.Name
	}
	for _, m := range h.o.Catalog.Metrics() {
		switch m.Unit {
		case semantic.UnitPercent:
			names[m.ID] = m.Name + " (%)"
		case semantic.UnitSeconds:
			names[m.ID] = m.Name + " (s)"
		default:
			names[m.ID] = m.Name
		}
	}
	var goals map[string]string
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.ID
		if n, ok := names[c.ID]; ok {
			out[i] = n
			continue
		}
		rest, ok := strings.CutPrefix(c.ID, "goal:")
		if !ok || h.o.Goals == nil {
			continue
		}
		if goals == nil {
			goals = map[string]string{}
			for _, sid := range scope.SiteIDs {
				gs, _ := h.o.Goals.ListGoalsBySite(ctx, scope.OrgID, sid)
				for _, g := range gs {
					goals[strconv.FormatInt(g.ID, 10)] = g.Name
				}
			}
		}
		num, kind, _ := strings.Cut(rest, ":")
		if g := goals[num]; g != "" {
			out[i] = g + " · " + strings.ReplaceAll(kind, "_", " ")
		}
	}
	return out
}

// WriteTable writes header and rows as csv, tsv or xlsx.
func WriteTable(w io.Writer, format string, header []string, res *semantic.Result) error {
	if format == "xlsx" {
		x, err := xlsx.NewWriter(w, "Report")
		if err != nil {
			return err
		}
		row := make([]any, len(header))
		for i, s := range header {
			row[i] = s
		}
		if err := x.WriteRow(row); err != nil {
			return err
		}
		for _, r := range res.Rows {
			for i, v := range r {
				if f, ok := toFloat(v); ok {
					n := xlsx.Num{V: f}
					if f != math.Trunc(f) {
						n.Format = xlsx.Decimal
					}
					row[i] = n
				} else {
					row[i] = cellText(v)
				}
			}
			if err := x.WriteRow(row[:len(r)]); err != nil {
				return err
			}
		}
		return x.Close()
	}
	c := csv.NewWriter(w)
	if format == "tsv" {
		c.Comma = '\t'
	}
	if err := c.Write(header); err != nil {
		return err
	}
	row := make([]string, len(header))
	for _, r := range res.Rows {
		for i, v := range r {
			if f, ok := toFloat(v); ok {
				row[i] = strconv.FormatFloat(f, 'f', -1, 64)
			} else {
				row[i] = csvCell(cellText(v))
			}
		}
		if err := c.Write(row[:len(r)]); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}

func cellText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// toFloat converts numeric result values (the engine returns ints, uints and floats).
func toFloat(v any) (float64, bool) {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(r.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(r.Uint()), true
	case reflect.Float32, reflect.Float64:
		return r.Float(), true
	}
	return 0, false
}

// FileStem keeps letters, digits, dot, dash and underscore (a safe Content-Disposition file name).
func FileStem(s string) string {
	var b strings.Builder
	for _, c := range strings.TrimSpace(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func registerEventWebhooks(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listEventWebhooks", Method: http.MethodGet, Path: "/api/v1/sites/{id}/webhooks",
		Summary: "List a site's event webhooks", Description: webhooksDescription, Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*EventWebhooksOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		n, err := h.eventStore(ctx)
		if err != nil {
			return nil, err
		}
		ws, err := n.Events.ListEventWebhooks(ctx, s.OrgID, s.ID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		edit := authz.Decide(p, authz.AlertsWrite, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
		out := &EventWebhooksOutput{}
		out.Body.Webhooks = make([]EventWebhookView, len(ws))
		for i, w := range ws {
			out.Body.Webhooks[i] = EventWebhookView{EventWebhook: w, Editable: edit}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createEventWebhook", Method: http.MethodPost, Path: "/api/v1/sites/{id}/webhooks", DefaultStatus: http.StatusCreated,
		Summary: "Create an event webhook", Description: "One webhook per site and channel. " + webhooksDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *EventWebhookCreateInput) (*EventWebhookOutput, error) {
		p, s, err := h.site(ctx, authz.AlertsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		n, err := h.eventStore(ctx)
		if err != nil {
			return nil, err
		}
		w := notify.EventWebhook{OrgID: s.OrgID, SiteID: s.ID, ChannelID: in.Body.ChannelID, Events: in.Body.Events,
			GoalIDs: append([]int64{}, in.Body.GoalIDs...), Enabled: in.Body.Enabled == nil || *in.Body.Enabled, CreatedBy: p.UserID}
		if err := h.checkEventWebhook(ctx, n, &w); err != nil {
			return nil, err
		}
		if w, err = n.Events.CreateEventWebhook(ctx, w); err != nil {
			if errors.Is(err, notify.ErrExists) {
				return nil, huma.Error409Conflict("this site already posts to that channel; edit that webhook")
			}
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "event_webhook.created", TargetType: "event_webhook",
			TargetID: fmt.Sprint(w.ID), Details: map[string]any{"channel_id": w.ChannelID, "events": w.Events}})
		return &EventWebhookOutput{Body: EventWebhookView{EventWebhook: w, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateEventWebhook", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/webhooks/{webhookId}",
		Summary: "Change, pause or resume an event webhook", Description: "Omitted fields stay. " + webhooksDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *EventWebhookPatchInput) (*EventWebhookOutput, error) {
		n, w, err := h.siteWebhook(ctx, in.EventWebhookInput, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		set(&w.ChannelID, in.Body.ChannelID)
		set(&w.Events, in.Body.Events)
		set(&w.GoalIDs, in.Body.GoalIDs)
		set(&w.Enabled, in.Body.Enabled)
		if err := h.checkEventWebhook(ctx, n, &w); err != nil {
			return nil, err
		}
		if w, err = n.Events.UpdateEventWebhook(ctx, w); err != nil {
			if errors.Is(err, notify.ErrExists) {
				return nil, huma.Error409Conflict("this site already posts to that channel; edit that webhook")
			}
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: w.OrgID, SiteID: w.SiteID, Action: "event_webhook.updated", TargetType: "event_webhook",
			TargetID: fmt.Sprint(w.ID), Details: map[string]any{"channel_id": w.ChannelID, "events": w.Events, "enabled": w.Enabled}})
		return &EventWebhookOutput{Body: EventWebhookView{EventWebhook: w, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteEventWebhook", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/webhooks/{webhookId}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete an event webhook", Description: webhooksDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *EventWebhookInput) (*struct{}, error) {
		n, w, err := h.siteWebhook(ctx, *in, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		if err := n.Events.DeleteEventWebhook(ctx, w.OrgID, w.ID); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: w.OrgID, SiteID: w.SiteID, Action: "event_webhook.deleted", TargetType: "event_webhook",
			TargetID: fmt.Sprint(w.ID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "testEventWebhook", Method: http.MethodPost, Path: "/api/v1/sites/{id}/webhooks/{webhookId}/test",
		Summary: "Send a sample event now", Description: "Posts a sample goal.reached (without goal reached order.created, or " +
			"refund.created with refunds but no orders) to the channel once, without retries, and logs the delivery.",
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *EventWebhookInput) (*DeliveryOutput, error) {
		n, w, err := h.siteWebhook(ctx, *in, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		_, s, err := h.site(ctx, authz.AlertsWrite, w.SiteID)
		if err != nil {
			return nil, err
		}
		d, err := n.TestEventWebhook(ctx, w, s)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: w.OrgID, SiteID: w.SiteID, Action: "event_webhook.tested", TargetType: "event_webhook",
			TargetID: fmt.Sprint(w.ID)})
		return &DeliveryOutput{Body: d}, nil
	})
}

// eventStore returns the notifications service when event webhooks are wired (503 otherwise).
func (h *handlers) eventStore(ctx context.Context) (*notify.Service, error) {
	n, err := h.notifier(ctx)
	if err != nil {
		return nil, err
	}
	if n.Events == nil {
		return nil, huma.Error503ServiceUnavailable("event webhooks are not available")
	}
	return n, nil
}

// siteWebhook loads an event webhook of a site and authorizes perm on the site; other sites' webhooks are 404.
func (h *handlers) siteWebhook(ctx context.Context, in EventWebhookInput, perm authz.Permission) (*notify.Service, notify.EventWebhook, error) {
	_, s, err := h.site(ctx, perm, in.ID)
	if err != nil {
		return nil, notify.EventWebhook{}, err
	}
	n, err := h.eventStore(ctx)
	if err != nil {
		return nil, notify.EventWebhook{}, err
	}
	w, err := n.Events.GetEventWebhook(ctx, s.OrgID, in.WebhookID)
	if err != nil || w.SiteID != s.ID {
		return nil, notify.EventWebhook{}, errNotFound("webhook")
	}
	return n, w, nil
}

// eventWebhook loads an event webhook of an org and authorizes perm on its site (the delivery log).
func (h *handlers) eventWebhook(ctx context.Context, orgID uint32, id int64, perm authz.Permission) (*notify.Service, notify.EventWebhook, error) {
	n, err := h.eventStore(ctx)
	if err != nil {
		return nil, notify.EventWebhook{}, err
	}
	w, err := n.Events.GetEventWebhook(ctx, orgID, id)
	if err == nil {
		_, _, err = h.site(ctx, perm, w.SiteID)
	}
	if err != nil {
		return nil, notify.EventWebhook{}, h.hide(ctx, orgID, err, "webhook")
	}
	return n, w, nil
}

// checkEventWebhook validates events, that the channel belongs to the org and that the goals belong to the site.
func (h *handlers) checkEventWebhook(ctx context.Context, n *notify.Service, w *notify.EventWebhook) error {
	slices.Sort(w.Events)
	w.Events = slices.Compact(w.Events)
	if err := notify.ValidateEventWebhook(*w); err != nil {
		return notifyError(ctx, err)
	}
	if _, err := n.Store.GetChannel(ctx, w.OrgID, w.ChannelID); err != nil {
		if errors.Is(err, notify.ErrNotFound) {
			return huma.Error422UnprocessableEntity("unknown notification channel")
		}
		return notifyError(ctx, err)
	}
	if len(w.GoalIDs) == 0 {
		return nil
	}
	if h.o.Goals == nil {
		return huma.Error503ServiceUnavailable("goals are not available")
	}
	gs, err := h.o.Goals.ListGoalsBySite(ctx, w.OrgID, w.SiteID)
	if err != nil {
		return notifyError(ctx, err)
	}
	for _, id := range w.GoalIDs {
		if !slices.ContainsFunc(gs, func(g sites.Goal) bool { return g.ID == id }) {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("goal %d is not a goal of this site", id))
		}
	}
	return nil
}
