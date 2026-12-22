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
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
)

// Alerts, scheduled reports and notification channels. Everything that sends data
// out needs alerts:write, never granted to OAuth clients.

const (
	alertsDescription = "Alerts watch one metric of a site per complete hour, day or week (site time zone) and notify " +
		"org members by email and notification channels once when the condition starts to hold and once when it stops. " +
		"Two more conditions: tracking_stopped (no event on the site for threshold hours) and unusual (the value leaves " +
		"the range expected from the same weekday, and hour, of the last baseline_weeks weeks); new_error_group sends, for every " +
		"period with them, the error groups first seen in it or back after being resolved (ignored groups never). " +
		"Reading needs stats:read on the site, writing alerts:write."
	reportsDescription = "Scheduled reports email key figures and top lists of one or more sites to org members " +
		"(verified addresses with stats:read on every site of the report, checked at send time). Listing shows the " +
		"reports whose sites you can read; writing needs alerts:write on every site of the report."
	channelsDescription = "Notification channels are Slack and Microsoft Teams incoming webhooks and generic webhooks " +
		"(signed with HMAC-SHA256, docs/api-and-mcp.md). URLs and secrets are stored encrypted and never shown again; " +
		"posts go only to public internet hosts over https. Writing needs alerts:write on the organization."
)

// AlertFields are the writable fields of a new alert.
type AlertFields struct {
	Name string `json:"name" minLength:"1" maxLength:"100"`
	notify.AlertRule
	Channels notify.Targets `json:"channels"`
	Enabled  *bool          `json:"enabled,omitempty" doc:"Default true."`
}

// AlertPatch changes some fields of an alert; omitted fields stay. Changing the rule resets its state.
type AlertPatch struct {
	Name          *string         `json:"name,omitempty" minLength:"1" maxLength:"100"`
	Metric        *string         `json:"metric,omitempty" minLength:"1" maxLength:"100"`
	Filter        *string         `json:"filter,omitempty" maxLength:"4000"`
	Period        *string         `json:"period,omitempty" enum:"hour,day,week"`
	Condition     *string         `json:"condition,omitempty" enum:"above,below,change_pct_up,change_pct_down,tracking_stopped,unusual,new_error_group"`
	Threshold     *float64        `json:"threshold,omitempty"`
	BaselineWeeks *int            `json:"baseline_weeks,omitempty" minimum:"0" maximum:"8"`
	MinChange     *float64        `json:"min_change,omitempty" minimum:"0"`
	Channels      *notify.Targets `json:"channels,omitempty"`
	Enabled       *bool           `json:"enabled,omitempty"`
}

// AlertView is an alert with what the caller may do.
type AlertView struct {
	notify.Alert
	Editable bool `json:"editable" doc:"You hold alerts:write on the site."`
}

// AlertsOutput is the response of listAlerts.
type AlertsOutput struct {
	Body struct {
		Alerts []AlertView `json:"alerts" nullable:"false"`
	}
}

// AlertOutput is the response of createAlert and updateAlert.
type AlertOutput struct{ Body AlertView }

// AlertCreateInput is the request of createAlert.
type AlertCreateInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body AlertFields
}

// AlertInput addresses one alert of a site.
type AlertInput struct {
	ID      uint32 `path:"id" doc:"The website, app or group (site id)"`
	AlertID int64  `path:"alertId" doc:"Alert id"`
}

// AlertPatchInput is the request of updateAlert.
type AlertPatchInput struct {
	AlertInput
	Body AlertPatch
}

// AlertPreviewInput is the request of previewAlert.
type AlertPreviewInput struct {
	ID   uint32 `path:"id" doc:"The website, app or group (site id)"`
	Body notify.AlertRule
}

// AlertPreviewOutput is the response of previewAlert.
type AlertPreviewOutput struct{ Body notify.Preview }

// DeliveriesOutput lists delivery log rows (newest first).
type DeliveriesOutput struct {
	Body struct {
		Deliveries []notify.Delivery `json:"deliveries" nullable:"false"`
	}
}

// seesEmails reports whether the caller may read members' email addresses in org: members:read, as for the members
// list, or alerts:write on the organization, which may make any member a recipient anyway. Everyone else (alerts:write
// on single sites only) sees them masked (a***@example.com) in recipient lists and delivery logs.
func seesEmails(ctx context.Context, org uint32) bool {
	p, err := principal(ctx)
	return err == nil && (authz.Decide(p, authz.MembersRead, authz.Org(org)).Allowed() || authz.Decide(p, authz.AlertsWrite, authz.Org(org)).Allowed())
}

// deliveriesOutput returns ds, with the addresses of email deliveries masked for callers who may not see them.
func deliveriesOutput(ctx context.Context, org uint32, ds []notify.Delivery) *DeliveriesOutput {
	if !seesEmails(ctx, org) {
		for i, d := range ds {
			if d.Kind == "email" {
				m := iam.MaskEmail(d.Target)
				ds[i].Target, ds[i].Error = m, strings.ReplaceAll(d.Error, d.Target, m)
			}
		}
	}
	out := &DeliveriesOutput{}
	out.Body.Deliveries = ds
	return out
}

// ReportView is a scheduled report with what the caller may do.
type ReportView struct {
	notify.Report
	Editable bool `json:"editable" doc:"You hold alerts:write on every site of the report."`
}

// ReportsOutput is the response of listReports.
type ReportsOutput struct {
	Body struct {
		Reports []ReportView `json:"reports" nullable:"false"`
	}
}

// ReportOutput is the response of createReport and updateReport.
type ReportOutput struct{ Body ReportView }

// OrgPathInput addresses an organization.
type OrgPathInput struct {
	ID uint32 `path:"id" doc:"Organization id"`
}

// ReportCreateInput is the request of createReport and previewReport.
type ReportCreateInput struct {
	ID   uint32 `path:"id" doc:"Organization id"`
	Body notify.ReportFields
}

// ReportInput addresses one report.
type ReportInput struct {
	ID       uint32 `path:"id" doc:"Organization id"`
	ReportID int64  `path:"reportId" doc:"Report id"`
}

// ReportPatch changes some fields of a report; omitted fields stay.
type ReportPatch struct {
	Name      *string           `json:"name,omitempty" minLength:"1" maxLength:"100"`
	SiteIDs   *[]uint32         `json:"site_ids,omitempty" minItems:"1" maxItems:"20"`
	Sections  *[]notify.Section `json:"sections,omitempty" minItems:"1" maxItems:"10"`
	Period    *string           `json:"period,omitempty" enum:"daily,weekly,monthly"`
	SendHour  *int              `json:"send_hour,omitempty" minimum:"0" maximum:"23"`
	Timezone  *string           `json:"timezone,omitempty" minLength:"1" maxLength:"64"`
	CSV       *bool             `json:"csv,omitempty"`
	PDF       *bool             `json:"pdf,omitempty"`
	MemberIDs *[]int64          `json:"member_ids,omitempty" minItems:"1" maxItems:"50"`
	Enabled   *bool             `json:"enabled,omitempty"`
}

// ReportPatchInput is the request of updateReport.
type ReportPatchInput struct {
	ReportInput
	Body ReportPatch
}

// ReportPreviewOutput is the response of previewReport.
type ReportPreviewOutput struct {
	Body struct {
		Subject string `json:"subject"`
		HTML    string `json:"html" doc:"The email HTML of the latest complete period; render it in a sandboxed iframe."`
	}
}

// DeliveryOutput is the response of the single-target test sends.
type DeliveryOutput struct{ Body notify.Delivery }

// DeliveriesInput filters listDeliveries.
type DeliveriesInput struct {
	ID        uint32 `path:"id" doc:"Organization id"`
	AlertID   int64  `query:"alert_id" doc:"Only this alert (needs stats:read on its site)."`
	ReportID  int64  `query:"report_id" doc:"Only this report (needs stats:read on its sites)."`
	WebhookID int64  `query:"webhook_id" doc:"Only this event webhook (needs stats:read on its site)."`
	Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

// ChannelFields are the fields of a new channel.
type ChannelFields struct {
	Name string `json:"name" minLength:"1" maxLength:"100" doc:"Unique in the organization, e.g. #ops."`
	Kind string `json:"kind" enum:"slack,teams,webhook"`
	URL  string `json:"url" minLength:"9" maxLength:"2048" format:"uri" doc:"https:// incoming webhook URL; stored encrypted."`
	// Language: members get emails in their own account language.
	Language string `json:"language,omitempty" required:"false" enum:"en,de" doc:"Language of the channel's message texts; default en. Webhook JSON field names stay English."`
}

// ChannelPatch changes a channel; omitted fields stay.
type ChannelPatch struct {
	Name         *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
	URL          *string `json:"url,omitempty" minLength:"9" maxLength:"2048" format:"uri"`
	Language     *string `json:"language,omitempty" enum:"en,de" doc:"Language of the channel's message texts."`
	RotateSecret bool    `json:"rotate_secret,omitempty" doc:"Webhooks: replace the signing secret (the new one is returned once)."`
}

// ChannelView is a channel with the number of alerts posting to it.
type ChannelView struct {
	notify.Channel
	UsedBy int `json:"used_by" doc:"Alerts that post to this channel."`
}

// ChannelsOutput is the response of listNotificationChannels.
type ChannelsOutput struct {
	Body struct {
		Channels []ChannelView `json:"channels" nullable:"false"`
		// Available is false without ADNEK_SECRET_KEY: channels cannot be created.
		Available bool `json:"available" doc:"Channels need ADNEK_SECRET_KEY on the server."`
	}
}

// ChannelOutput is the response of createNotificationChannel and updateNotificationChannel.
type ChannelOutput struct {
	Body struct {
		Channel ChannelView `json:"channel"`
		Secret  string      `json:"secret,omitempty" doc:"Webhook signing secret, shown only now (create and rotate)."`
	}
}

// ChannelCreateInput is the request of createNotificationChannel.
type ChannelCreateInput struct {
	ID   uint32 `path:"id" doc:"Organization id"`
	Body ChannelFields
}

// ChannelInput addresses one channel.
type ChannelInput struct {
	ID        uint32 `path:"id" doc:"Organization id"`
	ChannelID int64  `path:"channelId" doc:"Channel id"`
}

// ChannelPatchInput is the request of updateNotificationChannel.
type ChannelPatchInput struct {
	ChannelInput
	Body ChannelPatch
}

// Recipient is an org member who can receive notifications.
type Recipient struct {
	UserID   int64  `json:"user_id"`
	Name     string `json:"name"`
	Email    string `json:"email" doc:"Masked (a***@example.com) unless the caller holds members:read or alerts:write on the organization."`
	Verified bool   `json:"verified" doc:"Only verified addresses receive email."`
}

// RecipientsInput is the request of listNotificationRecipients.
type RecipientsInput struct {
	ID     uint32 `path:"id" doc:"Organization id"`
	SiteID uint32 `query:"site_id" doc:"Only members who can read this site (alerts); omitted: every member (reports, needs alerts:write on the organization)."`
}

// RecipientsOutput is the response of listNotificationRecipients.
type RecipientsOutput struct {
	Body struct {
		Recipients []Recipient `json:"recipients" nullable:"false"`
	}
}

func registerNotify(api huma.API, h *handlers) {
	registerAlerts(api, h)
	registerReports(api, h)
	registerChannels(api, h)

	huma.Register(api, op(huma.Operation{
		OperationID: "listDeliveries", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/deliveries",
		Summary: "List notification deliveries", Description: "The delivery log of alerts and scheduled reports, newest first " +
			"(kept 90 days). Without alert_id, report_id or webhook_id it needs alerts:write on the organization. Email recipients " +
			"are masked (a***@example.com) without members:read or alerts:write on the organization.",
		Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *DeliveriesInput) (*DeliveriesOutput, error) {
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		switch {
		case in.AlertID != 0:
			a, err := n.Store.GetAlert(ctx, in.ID, in.AlertID)
			if err == nil {
				_, _, err = h.site(ctx, authz.StatsRead, a.SiteID)
			}
			if err != nil {
				return nil, h.hide(ctx, in.ID, err, "alert")
			}
		case in.ReportID != 0:
			r, err := n.Store.GetReport(ctx, in.ID, in.ReportID)
			if err == nil {
				err = h.reportAccess(ctx, r, authz.StatsRead)
			}
			if err != nil {
				return nil, h.hide(ctx, in.ID, err, "report")
			}
		case in.WebhookID != 0:
			if _, _, err := h.eventWebhook(ctx, in.ID, in.WebhookID, authz.StatsRead); err != nil {
				return nil, err
			}
		default:
			if err := h.orgWrite(ctx, in.ID); err != nil {
				return nil, err
			}
		}
		ds, err := n.Store.ListDeliveries(ctx, notify.DeliveryFilter{OrgID: in.ID, AlertID: in.AlertID, ReportID: in.ReportID,
			WebhookID: in.WebhookID, Limit: in.Limit})
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		return deliveriesOutput(ctx, in.ID, ds), nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listNotificationRecipients", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/notification-recipients",
		Summary: "List members who can receive notifications", Description: "Org members (active accounts) to choose as alert " +
			"or report recipients. With site_id: members who can read that site (needs alerts:write on it); without: every " +
			"member (needs alerts:write on the organization). Addresses are masked (a***@example.com) unless the caller holds " +
			"members:read or alerts:write on the organization. Free-form addresses are not accepted (no spam relay).",
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *RecipientsInput) (*RecipientsOutput, error) {
		var site *sites.Site
		if in.SiteID != 0 {
			_, s, err := h.site(ctx, authz.AlertsWrite, in.SiteID)
			if err != nil {
				return nil, err
			}
			if s.OrgID != in.ID {
				return nil, errNotFound("site")
			}
			site = &s
		} else if err := h.orgWrite(ctx, in.ID); err != nil {
			return nil, err
		}
		if h.o.IAM == nil {
			return nil, huma.Error503ServiceUnavailable("user management is not available")
		}
		ms, err := h.o.IAM.Members(ctx, in.ID)
		if err != nil {
			slog.ErrorContext(ctx, "list members", "err", err)
			return nil, huma.Error500InternalServerError("could not list members")
		}
		out := &RecipientsOutput{}
		out.Body.Recipients = []Recipient{}
		email := iam.MaskEmail
		if seesEmails(ctx, in.ID) {
			email = func(s string) string { return s }
		}
		for _, m := range ms {
			if m.User.Status != "active" {
				continue
			}
			if site != nil {
				p := authz.Principal{Kind: authz.KindUser, UserID: m.User.ID, AAL: 2,
					Grants: authz.Grants{Orgs: map[uint32]authz.Membership{in.ID: {Role: m.Role}}, Sites: memberSiteGrants(m, in.ID)}}
				if !authz.Decide(p, authz.StatsRead, authz.Site(site.OrgID, site.ID, site.VisitorLogEnabled)).Allowed() {
					continue
				}
			}
			out.Body.Recipients = append(out.Body.Recipients, Recipient{UserID: m.User.ID, Name: m.User.Name,
				Email: email(m.User.Email), Verified: m.User.EmailVerifiedAt != nil})
		}
		return out, nil
	})
}

func registerAlerts(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listAlerts", Method: http.MethodGet, Path: "/api/v1/sites/{id}/alerts",
		Summary: "List the alerts of a site", Description: alertsDescription, Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteInput) (*AlertsOutput, error) {
		p, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		list, err := n.Store.ListAlerts(ctx, s.OrgID, s.ID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		edit := authz.Decide(p, authz.AlertsWrite, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
		out := &AlertsOutput{}
		out.Body.Alerts = make([]AlertView, len(list))
		for i, a := range list {
			out.Body.Alerts[i] = AlertView{Alert: a, Editable: edit}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createAlert", Method: http.MethodPost, Path: "/api/v1/sites/{id}/alerts", DefaultStatus: http.StatusCreated,
		Summary: "Create an alert", Description: alertsDescription, Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *AlertCreateInput) (*AlertOutput, error) {
		p, s, err := h.site(ctx, authz.AlertsWrite, in.ID)
		if err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		b := in.Body
		a := notify.Alert{OrgID: s.OrgID, SiteID: s.ID, Name: strings.TrimSpace(b.Name), AlertRule: b.AlertRule,
			Channels: b.Channels, Enabled: b.Enabled == nil || *b.Enabled, State: notify.StateOK, CreatedBy: p.UserID}
		if err := h.checkAlert(ctx, n, a, s); err != nil {
			return nil, err
		}
		if a, err = n.Store.CreateAlert(ctx, a); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: s.OrgID, SiteID: s.ID, Action: "alert.created", TargetType: "alert",
			TargetID: fmt.Sprint(a.ID), Details: map[string]any{"name": a.Name, "metric": a.Metric}})
		return &AlertOutput{Body: AlertView{Alert: a, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateAlert", Method: http.MethodPatch, Path: "/api/v1/sites/{id}/alerts/{alertId}",
		Summary: "Change, pause or resume an alert", Description: "Omitted fields stay. Changing the rule resets the alert to normal. " + alertsDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *AlertPatchInput) (*AlertOutput, error) {
		n, a, s, err := h.alert(ctx, in.AlertInput, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		rule := a.AlertRule
		set(&a.Name, b.Name)
		set(&a.Metric, b.Metric)
		set(&a.Filter, b.Filter)
		set(&a.Period, b.Period)
		set(&a.Condition, b.Condition)
		set(&a.Threshold, b.Threshold)
		set(&a.BaselineWeeks, b.BaselineWeeks)
		set(&a.MinChange, b.MinChange)
		set(&a.Channels, b.Channels)
		set(&a.Enabled, b.Enabled)
		a.Name = strings.TrimSpace(a.Name)
		if a.AlertRule != rule {
			a.State, a.LastValue, a.LastPeriod = notify.StateOK, nil, nil
		}
		if err := h.checkAlert(ctx, n, a, s); err != nil {
			return nil, err
		}
		if a, err = n.Store.UpdateAlert(ctx, a); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: a.OrgID, SiteID: a.SiteID, Action: "alert.updated", TargetType: "alert",
			TargetID: fmt.Sprint(a.ID), Details: map[string]any{"name": a.Name, "enabled": a.Enabled}})
		return &AlertOutput{Body: AlertView{Alert: a, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteAlert", Method: http.MethodDelete, Path: "/api/v1/sites/{id}/alerts/{alertId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete an alert", Description: "Deletes the alert and its delivery log. " + alertsDescription, Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *AlertInput) (*struct{}, error) {
		n, a, _, err := h.alert(ctx, *in, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		if err := n.Store.DeleteAlert(ctx, a.OrgID, a.ID); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: a.OrgID, SiteID: a.SiteID, Action: "alert.deleted", TargetType: "alert",
			TargetID: fmt.Sprint(a.ID), Details: map[string]any{"name": a.Name}})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "testAlert", Method: http.MethodPost, Path: "/api/v1/sites/{id}/alerts/{alertId}/test",
		Summary: "Send a test of an alert now", Description: "Sends a test message with the latest complete period to every " +
			"target of the alert, one attempt each, and returns what happened (also in the delivery log).",
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *AlertInput) (*DeliveriesOutput, error) {
		n, a, s, err := h.alert(ctx, *in, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		ds, err := n.TestAlert(ctx, a, s)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: a.OrgID, SiteID: a.SiteID, Action: "alert.tested", TargetType: "alert", TargetID: fmt.Sprint(a.ID)})
		return deliveriesOutput(ctx, a.OrgID, ds), nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "previewAlert", Method: http.MethodPost, Path: "/api/v1/sites/{id}/alerts/preview",
		Summary: "Simulate an alert rule", Description: "How often the rule would have fired: the last 7 days for hourly, " +
			"30 days for daily and 12 weeks for weekly alerts, with the value of every period.",
		Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *AlertPreviewInput) (*AlertPreviewOutput, error) {
		_, s, err := h.site(ctx, authz.StatsRead, in.ID)
		if err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		p, err := n.PreviewAlert(ctx, s, in.Body)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		return &AlertPreviewOutput{Body: p}, nil
	})
}

func registerReports(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listReports", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/reports",
		Summary: "List scheduled reports", Description: reportsDescription, Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *OrgPathInput) (*ReportsOutput, error) {
		p, err := h.require(ctx, authz.OrgRead, authz.Org(in.ID))
		if err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		list, err := n.Store.ListReports(ctx, in.ID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		out := &ReportsOutput{}
		var ids []uint32 // every site of every report, looked up once
		for _, r := range list {
			ids = append(ids, r.SiteIDs...)
		}
		byID, err := h.sitesByID(ctx, ids)
		if err != nil {
			return nil, err
		}
		out.Body.Reports = []ReportView{}
		for _, r := range list {
			if reportAllowed(p, r, byID, authz.StatsRead) {
				out.Body.Reports = append(out.Body.Reports, ReportView{Report: r, Editable: reportAllowed(p, r, byID, authz.AlertsWrite)})
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createReport", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/reports", DefaultStatus: http.StatusCreated,
		Summary: "Create a scheduled report", Description: reportsDescription, Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ReportCreateInput) (*ReportOutput, error) {
		if _, err := h.require(ctx, authz.OrgRead, authz.Org(in.ID)); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		p, _ := principal(ctx)
		r := notify.Report{OrgID: in.ID, ReportFields: in.Body, CreatedBy: p.UserID}
		r.Name = strings.TrimSpace(r.Name)
		if err := h.checkReport(ctx, n, r); err != nil {
			return nil, err
		}
		r.LastPeriod = notify.InitialPeriod(r, time.Now())
		if r, err = n.Store.CreateReport(ctx, r); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: r.OrgID, Action: "report.created", TargetType: "report", TargetID: fmt.Sprint(r.ID),
			Details: map[string]any{"name": r.Name, "site_ids": r.SiteIDs, "recipients": len(r.MemberIDs)}})
		return &ReportOutput{Body: ReportView{Report: r, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateReport", Method: http.MethodPatch, Path: "/api/v1/orgs/{id}/reports/{reportId}",
		Summary: "Change, pause or resume a scheduled report", Description: "Omitted fields stay. " + reportsDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ReportPatchInput) (*ReportOutput, error) {
		n, r, err := h.report(ctx, in.ReportInput, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		schedule := [3]any{r.Period, r.SendHour, r.Timezone}
		set(&r.Name, b.Name)
		set(&r.SiteIDs, b.SiteIDs)
		set(&r.Sections, b.Sections)
		set(&r.Period, b.Period)
		set(&r.SendHour, b.SendHour)
		set(&r.Timezone, b.Timezone)
		set(&r.CSV, b.CSV)
		set(&r.PDF, b.PDF)
		set(&r.MemberIDs, b.MemberIDs)
		set(&r.Enabled, b.Enabled)
		r.Name = strings.TrimSpace(r.Name)
		if err := h.checkReport(ctx, n, r); err != nil {
			return nil, err
		}
		if schedule != [3]any{r.Period, r.SendHour, r.Timezone} {
			r.LastPeriod = notify.InitialPeriod(r, time.Now())
		}
		if r, err = n.Store.UpdateReport(ctx, r); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: r.OrgID, Action: "report.updated", TargetType: "report", TargetID: fmt.Sprint(r.ID),
			Details: map[string]any{"name": r.Name, "enabled": r.Enabled}})
		return &ReportOutput{Body: ReportView{Report: r, Editable: true}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteReport", Method: http.MethodDelete, Path: "/api/v1/orgs/{id}/reports/{reportId}", DefaultStatus: http.StatusNoContent,
		Summary: "Delete a scheduled report", Description: reportsDescription, Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ReportInput) (*struct{}, error) {
		n, r, err := h.report(ctx, *in, authz.AlertsWrite)
		if err != nil {
			return nil, err
		}
		if err := n.Store.DeleteReport(ctx, r.OrgID, r.ID); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: r.OrgID, Action: "report.deleted", TargetType: "report", TargetID: fmt.Sprint(r.ID),
			Details: map[string]any{"name": r.Name}})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "testReport", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/reports/{reportId}/test",
		Summary: "Send a scheduled report to yourself now", Description: "Renders the latest complete period and emails it to " +
			"you only (a signed-in member with a verified address).",
		Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ReportInput) (*DeliveryOutput, error) {
		n, r, err := h.report(ctx, *in, authz.StatsRead)
		if err != nil {
			return nil, err
		}
		p, _ := principal(ctx)
		if p.Kind != authz.KindUser {
			return nil, problem(http.StatusForbidden, authz.ReasonRole, "a test report goes to your own email: use a user credential")
		}
		d, err := n.TestReport(ctx, r, p.UserID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: r.OrgID, Action: "report.tested", TargetType: "report", TargetID: fmt.Sprint(r.ID)})
		return &DeliveryOutput{Body: d}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "previewReport", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/reports/preview",
		Summary: "Render a scheduled report", Description: "The email (subject and HTML) the report would send for its latest " +
			"complete period. Needs stats:read on every site.",
		Tags: []string{"notifications"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *ReportCreateInput) (*ReportPreviewOutput, error) {
		if _, err := h.require(ctx, authz.OrgRead, authz.Org(in.ID)); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		r := notify.Report{OrgID: in.ID, ReportFields: in.Body}
		if err := notify.ValidateReport(h.o.Catalog, r.ReportFields); err != nil {
			return nil, notifyError(ctx, err)
		}
		if err := h.reportAccess(ctx, r, authz.StatsRead); err != nil {
			return nil, err
		}
		html, subject, err := n.PreviewReport(ctx, r, h.requestLang(ctx))
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		out := &ReportPreviewOutput{}
		out.Body.Subject, out.Body.HTML = subject, html
		return out, nil
	})
}

func registerChannels(api huma.API, h *handlers) {
	huma.Register(api, op(huma.Operation{
		OperationID: "listNotificationChannels", Method: http.MethodGet, Path: "/api/v1/orgs/{id}/notification-channels",
		Summary: "List notification channels", Description: channelsDescription, Tags: []string{"notifications"},
	}, string(authz.OrgRead), false), func(ctx context.Context, in *OrgPathInput) (*ChannelsOutput, error) {
		if _, err := h.require(ctx, authz.OrgRead, authz.Org(in.ID)); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		list, err := n.Store.ListChannels(ctx, in.ID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		used, err := n.Store.ChannelUsage(ctx, in.ID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		out := &ChannelsOutput{}
		out.Body.Available = n.ChannelsAvailable()
		out.Body.Channels = make([]ChannelView, len(list))
		for i, c := range list {
			out.Body.Channels[i] = ChannelView{Channel: c, UsedBy: used[c.ID]}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createNotificationChannel", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/notification-channels",
		DefaultStatus: http.StatusCreated, Summary: "Add a notification channel", Description: channelsDescription,
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ChannelCreateInput) (*ChannelOutput, error) {
		if err := h.orgWrite(ctx, in.ID); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		p, _ := principal(ctx)
		c, secret, err := n.NewChannel(ctx, in.ID, in.Body.Name, in.Body.Kind, in.Body.URL, in.Body.Language, p.UserID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.ID, Action: "notification_channel.created", TargetType: "notification_channel",
			TargetID: fmt.Sprint(c.ID), Details: map[string]any{"name": c.Name, "kind": c.Kind, "host": c.Host, "language": c.Language}})
		out := &ChannelOutput{}
		out.Body.Channel, out.Body.Secret = ChannelView{Channel: c}, secret
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateNotificationChannel", Method: http.MethodPatch, Path: "/api/v1/orgs/{id}/notification-channels/{channelId}",
		Summary: "Rename a channel, change its URL or rotate its secret", Description: channelsDescription, Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ChannelPatchInput) (*ChannelOutput, error) {
		if err := h.orgWrite(ctx, in.ID); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		c, secret, err := n.UpdateChannel(ctx, in.ID, in.ChannelID, notify.ChannelPatch{Name: in.Body.Name, URL: in.Body.URL,
			Language: in.Body.Language, RotateSecret: in.Body.RotateSecret})
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.ID, Action: "notification_channel.updated", TargetType: "notification_channel",
			TargetID: fmt.Sprint(c.ID), Details: map[string]any{"name": c.Name, "url_changed": in.Body.URL != nil, "secret_rotated": in.Body.RotateSecret,
				"language": c.Language}})
		out := &ChannelOutput{}
		out.Body.Channel, out.Body.Secret = ChannelView{Channel: c}, secret
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteNotificationChannel", Method: http.MethodDelete, Path: "/api/v1/orgs/{id}/notification-channels/{channelId}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete a notification channel",
		Description: "Alerts that post to it log a failed delivery until they are changed. " + channelsDescription,
		Tags:        []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ChannelInput) (*struct{}, error) {
		if err := h.orgWrite(ctx, in.ID); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		if err := n.Store.DeleteChannel(ctx, in.ID, in.ChannelID); err != nil {
			return nil, notifyError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.ID, Action: "notification_channel.deleted", TargetType: "notification_channel", TargetID: fmt.Sprint(in.ChannelID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "testNotificationChannel", Method: http.MethodPost, Path: "/api/v1/orgs/{id}/notification-channels/{channelId}/test",
		Summary: "Send a test message to a channel", Description: "Posts a sample alert now (one attempt) and returns the delivery. " +
			"A successful test from a browser session verifies the channel (verified_at): AI clients (MCP) may only send to verified channels.",
		Tags: []string{"notifications"},
	}, string(authz.AlertsWrite), false), func(ctx context.Context, in *ChannelInput) (*DeliveryOutput, error) {
		if err := h.orgWrite(ctx, in.ID); err != nil {
			return nil, err
		}
		n, err := h.notifier(ctx)
		if err != nil {
			return nil, err
		}
		c, err := n.Store.GetChannel(ctx, in.ID, in.ChannelID)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		d, err := n.TestChannel(ctx, c)
		if err != nil {
			return nil, notifyError(ctx, err)
		}
		// A person saw the test arrive: the channel is verified, MCP clients may send to it (concept §7, T2). Only
		// verified_at is written, and only if the URL is still the tested one: a change made meanwhile stays.
		p, _ := principal(ctx)
		verified := d.Status == notify.StatusSent && p.Cred.Type == authz.CredSession && p.Agent == nil
		if verified {
			if verified, err = n.Store.VerifyChannel(ctx, in.ID, c.ID, c.URLSealed, time.Now()); err != nil {
				return nil, notifyError(ctx, err)
			}
		}
		h.audit(ctx, audit.Event{OrgID: in.ID, Action: "notification_channel.tested", TargetType: "notification_channel", TargetID: fmt.Sprint(c.ID),
			Details: map[string]any{"verified": verified}})
		return &DeliveryOutput{Body: d}, nil
	})
}

// notifier returns the notifications service, or 503 when it is not wired (OpenAPI generation, tests).
func (h *handlers) notifier(ctx context.Context) (*notify.Service, error) {
	if _, err := principal(ctx); err != nil {
		return nil, err
	}
	if h.o.Notify == nil {
		return nil, huma.Error503ServiceUnavailable("notifications are not available")
	}
	return h.o.Notify, nil
}

// orgWrite authorizes alerts:write on the organization (channels, the org-wide log). Credentials restricted to
// some sites cannot change org-wide notification settings (authz.Decide).
func (h *handlers) orgWrite(ctx context.Context, orgID uint32) error {
	_, err := h.require(ctx, authz.AlertsWrite, authz.Org(orgID))
	return err
}

// alert loads an alert of a site and authorizes perm on the site. Unknown alerts, alerts of other sites and
// invisible sites are the same 404.
func (h *handlers) alert(ctx context.Context, in AlertInput, perm authz.Permission) (*notify.Service, notify.Alert, sites.Site, error) {
	_, s, err := h.site(ctx, perm, in.ID)
	if err != nil {
		return nil, notify.Alert{}, s, err
	}
	n, err := h.notifier(ctx)
	if err != nil {
		return nil, notify.Alert{}, s, err
	}
	a, err := n.Store.GetAlert(ctx, s.OrgID, in.AlertID)
	if err == nil && a.SiteID != s.ID {
		err = notify.ErrNotFound
	}
	if err != nil {
		return nil, a, s, notifyError(ctx, err)
	}
	return n, a, s, nil
}

// report loads a report of an org and authorizes perm on every one of its sites (404 if the caller cannot read
// them all, 403 without perm).
func (h *handlers) report(ctx context.Context, in ReportInput, perm authz.Permission) (*notify.Service, notify.Report, error) {
	p, err := h.require(ctx, authz.OrgRead, authz.Org(in.ID))
	if err != nil {
		return nil, notify.Report{}, err
	}
	n, err := h.notifier(ctx)
	if err != nil {
		return nil, notify.Report{}, err
	}
	r, err := n.Store.GetReport(ctx, in.ID, in.ReportID)
	if err != nil {
		return nil, r, notifyError(ctx, err)
	}
	byID, err := h.sitesByID(ctx, r.SiteIDs)
	if err != nil {
		return nil, r, err
	}
	if !reportAllowed(p, r, byID, authz.StatsRead) {
		return nil, r, errNotFound("report")
	}
	if err := h.reportAccessIn(ctx, r, byID, perm); err != nil {
		return nil, r, err
	}
	return n, r, nil
}

// sitesByID loads the sites of ids in one lookup.
func (h *handlers) sitesByID(ctx context.Context, ids []uint32) (map[uint32]sites.Site, error) {
	list, err := h.o.Sites.SitesByIDs(ctx, ids)
	if err != nil {
		slog.ErrorContext(ctx, "load sites", "err", err)
		return nil, huma.Error500InternalServerError("could not check site access")
	}
	byID := make(map[uint32]sites.Site, len(list))
	for _, s := range list {
		byID[s.ID] = s
	}
	return byID, nil
}

// reportAllowed reports whether p holds perm on every existing site of r (byID; deleted sites are skipped).
func reportAllowed(p authz.Principal, r notify.Report, byID map[uint32]sites.Site, perm authz.Permission) bool {
	for _, id := range r.SiteIDs {
		s, ok := byID[id]
		if ok && (s.OrgID != r.OrgID || !authz.Decide(p, perm, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()) {
			return false
		}
	}
	return true
}

// reportAccess authorizes perm on every site of r; sites of other orgs or unknown ids are 404.
func (h *handlers) reportAccess(ctx context.Context, r notify.Report, perm authz.Permission) error {
	byID, err := h.sitesByID(ctx, r.SiteIDs)
	if err != nil {
		return err
	}
	return h.reportAccessIn(ctx, r, byID, perm)
}

// reportAccessIn is reportAccess with r's sites already loaded.
func (h *handlers) reportAccessIn(ctx context.Context, r notify.Report, byID map[uint32]sites.Site, perm authz.Permission) error {
	for _, id := range r.SiteIDs {
		s, ok := byID[id]
		if !ok || s.OrgID != r.OrgID {
			return errNotFound("site")
		}
		if _, err := h.require(ctx, perm, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)); err != nil {
			var pe *Problem
			if !errors.As(err, &pe) {
				return errNotFound("site")
			}
			return err
		}
		if err := h.groupReadable(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// groupReadable requires stats:read on every member of a group, as querying the group does: its alerts, scheduled
// reports and PDFs show the members' numbers. Websites and apps pass.
func (h *handlers) groupReadable(ctx context.Context, s sites.Site) error {
	if s.Kind != sites.KindGroup || h.o.CustomReports == nil {
		return nil
	}
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	_, _, err = sites.ExpandGroups(ctx, h.o.CustomReports, h.o.Sites, []sites.Site{s}, func(m sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(m.OrgID, m.ID, m.VisitorLogEnabled)).Allowed()
	})
	switch {
	case errors.Is(err, sites.ErrGroupMemberDenied):
		return problem(http.StatusForbidden, authz.ReasonRole, err.Error())
	case err != nil:
		slog.ErrorContext(ctx, "expand groups", "err", err)
		return huma.Error500InternalServerError("could not check site access")
	}
	return nil
}

// checkAlert validates an alert's rule and targets (members of the org, channels of the org) and, on a group, that
// the caller may read its members.
func (h *handlers) checkAlert(ctx context.Context, n *notify.Service, a notify.Alert, site sites.Site) error {
	if err := h.groupReadable(ctx, site); err != nil {
		return err
	}
	if a.Name == "" {
		return huma.Error422UnprocessableEntity("enter a name")
	}
	if err := notify.ValidateRule(h.o.Catalog, a.AlertRule); err != nil {
		return notifyError(ctx, err)
	}
	if err := notify.ValidateTargets(a.Channels); err != nil {
		return notifyError(ctx, err)
	}
	if err := h.checkMembers(ctx, a.OrgID, a.Channels.MemberIDs); err != nil {
		return err
	}
	for _, id := range a.Channels.ChannelIDs {
		if _, err := n.Store.GetChannel(ctx, a.OrgID, id); err != nil {
			if errors.Is(err, notify.ErrNotFound) {
				return huma.Error422UnprocessableEntity(fmt.Sprintf("channel %d is not a channel of this organization", id))
			}
			return notifyError(ctx, err)
		}
	}
	return nil
}

// checkReport validates a report and authorizes alerts:write on all its sites.
func (h *handlers) checkReport(ctx context.Context, _ *notify.Service, r notify.Report) error {
	if err := notify.ValidateReport(h.o.Catalog, r.ReportFields); err != nil {
		return notifyError(ctx, err)
	}
	if err := h.reportAccess(ctx, r, authz.AlertsWrite); err != nil {
		return err
	}
	return h.checkMembers(ctx, r.OrgID, r.MemberIDs)
}

// checkMembers requires every id to be a member of the org (recipients are never free-form addresses).
func (h *handlers) checkMembers(ctx context.Context, orgID uint32, ids []int64) error {
	if len(ids) == 0 || h.o.IAM == nil {
		return nil
	}
	ms, err := h.o.IAM.Members(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "list members", "err", err)
		return huma.Error500InternalServerError("could not check recipients")
	}
	for _, id := range ids {
		if !slices.ContainsFunc(ms, func(m iam.Member) bool { return m.User.ID == id }) {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("user %d is not a member of this organization", id))
		}
	}
	return nil
}

// hide answers 404 for objects of another org or invisible sites, keeping other errors.
func (h *handlers) hide(ctx context.Context, _ uint32, err error, what string) error {
	var pe *Problem
	if errors.Is(err, notify.ErrNotFound) || !errors.As(err, &pe) {
		return errNotFound(what)
	}
	return err
}

// memberSiteGrants are a member's site grants in orgID as authz grants.
func memberSiteGrants(m iam.Member, orgID uint32) map[uint32]authz.SiteGrant {
	out := map[uint32]authz.SiteGrant{}
	for _, g := range m.SiteGrants {
		out[g.SiteID] = authz.SiteGrant{OrgID: orgID, Role: g.Role}
	}
	return out
}

// notifyError maps notify and query errors to problem responses.
func notifyError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, notify.ErrNotFound):
		return errNotFound("resource")
	case errors.Is(err, notify.ErrExists):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, notify.ErrInvalid):
		return huma.Error422UnprocessableEntity(strings.TrimPrefix(err.Error(), notify.ErrInvalid.Error()+": "))
	case errors.Is(err, notify.ErrUnavailable):
		return huma.Error503ServiceUnavailable(err.Error())
	}
	return queryError(ctx, err, "notification operation failed") // query errors (previews, tests); 500 otherwise
}
