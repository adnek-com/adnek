package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/sites"
)

// Alerts, scheduled reports and event webhooks over MCP (concept §7 "Nach außen", §3 principle 4): every change that
// can send data out of adnek is tier T2, a person approves it in adnek, and it may only send to destinations that
// already exist and are verified:
//
//   - members: active members of the organization with a verified email address who can read the site (every site of
//     a report); adnek checks the recipient again when it sends;
//   - notification channels (Slack, Teams, signed webhooks): verified_at is set, i.e. a person sent a successful test
//     to the channel from the web UI since its URL was last set.
//
// New destinations (channels, addresses) and share links have no tool (T3): the error names the settings page.

const outboundNote = " Sends only to existing, verified destinations (list_notification_targets): members with a verified " +
	"email who can read the site, and notification channels a person verified with a test in adnek; new destinations " +
	"are added in the web UI only. Needs alerts:write and a person's approval in adnek (T2)." + writeNote

const (
	listTargetsDescription = "The destinations alerts, scheduled reports and webhooks of a site may send to over MCP: members " +
		"(user_id, name, verified: a verified email address and read access to the site) and notification channels (id, name, " +
		"kind, verified: a person sent a successful test from adnek). Only verified ones can be used; new ones are added at settings_url. Needs alerts:write."
	saveAlertDescription = "Create an alert of a site, or change one (id from list_alerts): it watches one metric per complete hour, day " +
		"or week (or tracking_stopped, unusual, new_error_group) and notifies its members and channels when the condition starts and stops to hold." + outboundNote
	deleteAlertDescription     = "Delete an alert of a site (id from list_alerts) with its delivery log. Needs alerts:write and a person's approval in adnek (T2)." + writeNote
	saveReportsDescription     = "Create a scheduled email report of one or more sites, or change one (id from list_scheduled_reports): sections of key figures and top lists, sent daily, weekly or monthly to members." + outboundNote
	deleteScheduledDescription = "Delete a scheduled report (id from list_scheduled_reports). Needs alerts:write on all its sites and a person's approval in adnek (T2)." + writeNote
	saveWebhookDescription     = "Create an event webhook of a site, or change one (id from the site's webhooks): a verified notification channel receives goal reached, orders, refunds or new error groups as they happen." + outboundNote
	deleteWebhookDescription   = "Delete an event webhook of a site. Needs alerts:write and a person's approval in adnek (T2)." + writeNote
	sendTestDescription        = "Send a test now: of an alert to all its members and channels, of an event webhook to its channel, or of a scheduled report to " +
		"the email of the person who approves it. Every destination must be verified." + outboundNote
)

// NotificationTargetsOutput is the result of list_notification_targets.
type NotificationTargetsOutput struct {
	Members     []TargetMember  `json:"members"`
	Channels    []TargetChannel `json:"channels"`
	SettingsURL string          `json:"settings_url" jsonschema:"Where a person adds and verifies channels (Settings › Notification channels)."`
}

// TargetMember is a member who may receive notifications of the site.
type TargetMember struct {
	UserID   int64  `json:"user_id"`
	Name     string `json:"name"`
	Verified bool   `json:"verified" jsonschema:"true: a verified email address; only verified members can be used."`
}

// TargetChannel is a notification channel of the organization.
type TargetChannel struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind" jsonschema:"slack, teams or webhook"`
	Verified bool   `json:"verified" jsonschema:"true: a person sent a successful test from adnek; only verified channels can be used."`
}

func (t tools) listNotificationTargets(ctx context.Context, req *mcp.CallToolRequest, in SiteArg) (*mcp.CallToolResult, NotificationTargetsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.AlertsWrite, in.SiteID)
	if err != nil {
		return nil, NotificationTargetsOutput{}, err
	}
	s := list[0]
	out := NotificationTargetsOutput{Members: []TargetMember{}, Channels: []TargetChannel{}, SettingsURL: t.uiURL("/settings/channels")}
	ms, err := t.recipients(ctx, p, s)
	if err != nil {
		return nil, out, err
	}
	for _, m := range ms {
		out.Members = append(out.Members, TargetMember{UserID: m.UserID, Name: m.Name, Verified: m.Verified})
	}
	cs, err := t.channels(ctx, p, s.OrgID)
	if err != nil {
		return nil, out, err
	}
	for _, c := range cs {
		out.Channels = append(out.Channels, TargetChannel{ID: c.ID, Name: c.Name, Kind: c.Kind, Verified: c.VerifiedAt != nil})
	}
	return nil, out, nil
}

// recipients are the members who may receive notifications of site s, as the REST API lists them for p.
func (t tools) recipients(ctx context.Context, p authz.Principal, s sites.Site) ([]api.Recipient, error) {
	var r struct {
		Recipients []api.Recipient `json:"recipients"`
	}
	err := t.get(ctx, p, "/api/v1/orgs/"+strconv.FormatUint(uint64(s.OrgID), 10)+"/notification-recipients?site_id="+
		strconv.FormatUint(uint64(s.ID), 10), &r)
	return r.Recipients, err
}

func (t tools) channels(ctx context.Context, p authz.Principal, orgID uint32) ([]notify.Channel, error) {
	var r struct {
		Channels []notify.Channel `json:"channels"`
	}
	err := t.get(ctx, p, "/api/v1/orgs/"+strconv.FormatUint(uint64(orgID), 10)+"/notification-channels", &r)
	return r.Channels, err
}

// verifiedTargets checks that every member is a verified recipient of every site of ss and every channel a verified
// channel of their org (concept §7: existing, verified destinations only).
func (t tools) verifiedTargets(ctx context.Context, p authz.Principal, ss []sites.Site, members, channels []int64) error {
	for _, s := range ss {
		if len(members) == 0 {
			break
		}
		rs, err := t.recipients(ctx, p, s)
		if err != nil {
			return err
		}
		for _, id := range members {
			if !slices.ContainsFunc(rs, func(r api.Recipient) bool { return r.UserID == id && r.Verified }) {
				return deniedError(fmt.Sprintf("member %d is not a member with a verified email address who can read %s: AI clients send "+
					"only to existing, verified destinations (list_notification_targets); a person adds others at %s", id, s.Name, t.uiURL("/settings/members")))
			}
		}
	}
	if len(channels) == 0 {
		return nil
	}
	cs, err := t.channels(ctx, p, ss[0].OrgID)
	if err != nil {
		return err
	}
	for _, id := range channels {
		i := slices.IndexFunc(cs, func(c notify.Channel) bool { return c.ID == id })
		if i < 0 || cs[i].VerifiedAt == nil {
			return deniedError(fmt.Sprintf("channel %d is not a verified notification channel of this organization: AI clients send only "+
				"to channels a person verified with a test in adnek (list_notification_targets); new channels and tests at %s", id, t.uiURL("/settings/channels")))
		}
	}
	return nil
}

// ---- Alerts

// AlertRuleArg is notify.AlertRule with the optional fields optional in the tool schema.
type AlertRuleArg struct {
	Metric        string  `json:"metric" jsonschema:"Metric id from get_catalog, or a goal metric (goal:<id>:conversions); tracking_stopped and new_error_group ignore it."`
	Filter        string  `json:"filter,omitempty" jsonschema:"Optional segment in the Matomo segment syntax, e.g. country==DE."`
	Period        string  `json:"period" jsonschema:"hour, day or week (Monday-Sunday), in the site's time zone."`
	Condition     string  `json:"condition" jsonschema:"above, below, change_pct_up, change_pct_down, tracking_stopped, unusual or new_error_group."`
	Threshold     float64 `json:"threshold,omitempty" jsonschema:"above/below: the value; change_pct_*: percent; tracking_stopped: hours without events (1-72); unusual: sensitivity (3 is a good start)."`
	BaselineWeeks int     `json:"baseline_weeks,omitempty" jsonschema:"unusual: weeks of history (4-8, default 6)."`
	MinChange     float64 `json:"min_change,omitempty" jsonschema:"unusual: the smallest difference that counts, in the metric's unit."`
}

// SaveAlertInput is the argument of save_alert.
type SaveAlertInput struct {
	ID     int64  `json:"id,omitempty" jsonschema:"Change this alert (id from list_alerts); omit to create one."`
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	Name   string `json:"name" jsonschema:"Display name, 1-100 characters."`
	AlertRuleArg
	MemberIDs  []int64 `json:"member_ids,omitempty" jsonschema:"Members to email (user_id of verified members from list_notification_targets). When changing: omit to keep them."`
	ChannelIDs []int64 `json:"channel_ids,omitempty" jsonschema:"Verified channels to post to (list_notification_targets). When changing: omit to keep them."`
	Enabled    *bool   `json:"enabled,omitempty" jsonschema:"false pauses the alert (default true)."`
	WriteOptions
}

type alertDiff struct {
	Name string `json:"name"`
	notify.AlertRule
	MemberIDs  []int64 `json:"member_ids"`
	ChannelIDs []int64 `json:"channel_ids"`
	Enabled    bool    `json:"enabled"`
}

func diffOf(a notify.Alert) alertDiff {
	return alertDiff{Name: a.Name, AlertRule: a.AlertRule, MemberIDs: nonNilIDs(a.Channels.MemberIDs), ChannelIDs: nonNilIDs(a.Channels.ChannelIDs), Enabled: a.Enabled}
}

func nonNilIDs(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

// alertOf finds alert id of site s as p sees it (GET /sites/{id}/alerts).
func (t tools) alertOf(ctx context.Context, p authz.Principal, s sites.Site, id int64) (notify.Alert, error) {
	var r struct {
		Alerts []notify.Alert `json:"alerts"`
	}
	if err := t.get(ctx, p, siteBase(s)+"/alerts", &r); err != nil {
		return notify.Alert{}, err
	}
	if i := slices.IndexFunc(r.Alerts, func(a notify.Alert) bool { return a.ID == id }); i >= 0 {
		return r.Alerts[i], nil
	}
	return notify.Alert{}, notFoundIn("alert", id, "list_alerts")
}

func planAlert(t tools, ctx context.Context, p authz.Principal, in SaveAlertInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	rule := notify.AlertRule(in.AlertRuleArg)
	after := alertDiff{Name: in.Name, AlertRule: rule, MemberIDs: nonNilIDs(in.MemberIDs), ChannelIDs: nonNilIDs(in.ChannelIDs),
		Enabled: in.Enabled == nil || *in.Enabled}
	change := approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "create", Object: "alert", Label: in.Name, SiteID: s.ID}}
	summary := "Create the alert “" + in.Name + "” on " + s.Name
	if in.ID == 0 {
		change.Diff.Fields = fieldsOf(nil, after)
		change.Requests = []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/alerts", Body: jsonBody(api.AlertFields{
			Name: in.Name, AlertRule: rule, Channels: notify.Targets{MemberIDs: after.MemberIDs, ChannelIDs: after.ChannelIDs}, Enabled: in.Enabled})}}
	} else {
		old, err := t.alertOf(ctx, p, s, in.ID)
		if err != nil {
			return plan{}, err
		}
		before := diffOf(old)
		if in.MemberIDs == nil {
			after.MemberIDs = before.MemberIDs
		}
		if in.ChannelIDs == nil {
			after.ChannelIDs = before.ChannelIDs
		}
		if in.Enabled == nil {
			after.Enabled = before.Enabled
		}
		targets := notify.Targets{MemberIDs: after.MemberIDs, ChannelIDs: after.ChannelIDs}
		change.Diff.Action, change.Diff.Label, change.Diff.Fields = "update", old.Name, fieldsOf(before, after)
		change.Requests = []approval.Request{{Method: http.MethodPatch, Path: siteBase(s) + "/alerts/" + strconv.FormatInt(in.ID, 10),
			Body: jsonBody(api.AlertPatch{Name: &in.Name, Metric: &rule.Metric, Filter: &rule.Filter, Period: &rule.Period,
				Condition: &rule.Condition, Threshold: &rule.Threshold, BaselineWeeks: &rule.BaselineWeeks, MinChange: &rule.MinChange,
				Channels: &targets, Enabled: &after.Enabled})}}
		summary = "Change the alert “" + old.Name + "” on " + s.Name
	}
	if err := t.verifiedTargets(ctx, p, list, after.MemberIDs, after.ChannelIDs); err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: s.OrgID, summary: summary, change: change}, nil
}

// DeleteAlertInput is the argument of delete_alert and delete_webhook.
type DeleteAlertInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	ID     int64  `json:"id" jsonschema:"The alert's or webhook's id."`
	WriteOptions
}

func planDeleteAlert(t tools, ctx context.Context, p authz.Principal, in DeleteAlertInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.alertOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete the alert “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "alert", Label: old.Name,
			SiteID: s.ID, Fields: removed(diffOf(old))}, Requests: []approval.Request{{Method: http.MethodDelete,
			Path: siteBase(s) + "/alerts/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Scheduled reports

// SaveScheduledReportInput is the argument of save_scheduled_report.
type SaveScheduledReportInput struct {
	ID        int64            `json:"id,omitempty" jsonschema:"Change this report (id from list_scheduled_reports); omit to create one."`
	Name      string           `json:"name" jsonschema:"Display name, 1-100 characters."`
	SiteIDs   []uint32         `json:"site_ids" jsonschema:"1-20 websites or apps of the organization."`
	Sections  []notify.Section `json:"sections" jsonschema:"1-10 sections: {kind: kpis|top, metrics (1-8 catalog ids), dimension (top), limit (top, default 10), title}."`
	Period    string           `json:"period" jsonschema:"daily (yesterday), weekly (Monday-Sunday, sent Monday) or monthly (the previous month, sent on the 1st)."`
	SendHour  int              `json:"send_hour,omitempty" jsonschema:"Local hour 0-23 the report is sent at."`
	Timezone  string           `json:"timezone" jsonschema:"IANA time zone of the periods and the send hour, e.g. Europe/Berlin."`
	CSV       bool             `json:"csv,omitempty" jsonschema:"Attach CSV files."`
	PDF       bool             `json:"pdf,omitempty" jsonschema:"Attach a PDF."`
	MemberIDs []int64          `json:"member_ids" jsonschema:"1-50 recipients: verified members who can read every site (list_notification_targets)."`
	Enabled   *bool            `json:"enabled,omitempty" jsonschema:"false pauses it (default true)."`
	WriteOptions
}

func orgBase(orgID uint32) string { return "/api/v1/orgs/" + strconv.FormatUint(uint64(orgID), 10) }

// reportOfOrg finds scheduled report id as p sees it (GET /orgs/{id}/reports).
func (t tools) scheduledReportOf(ctx context.Context, p authz.Principal, orgID uint32, id int64) (notify.Report, error) {
	var r struct {
		Reports []notify.Report `json:"reports"`
	}
	if err := t.get(ctx, p, orgBase(orgID)+"/reports", &r); err != nil {
		return notify.Report{}, err
	}
	if i := slices.IndexFunc(r.Reports, func(x notify.Report) bool { return x.ID == id }); i >= 0 {
		return r.Reports[i], nil
	}
	return notify.Report{}, notFoundIn("scheduled report", id, "list_scheduled_reports")
}

func planScheduledReport(t tools, ctx context.Context, p authz.Principal, in SaveScheduledReportInput) (plan, error) {
	if len(in.SiteIDs) == 0 {
		return plan{}, errors.New("site_ids takes 1-20 sites")
	}
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteIDs...)
	if err != nil {
		return plan{}, err
	}
	orgID := list[0].OrgID
	f := notify.ReportFields{Name: in.Name, SiteIDs: in.SiteIDs, Sections: in.Sections, Period: in.Period, SendHour: in.SendHour,
		Timezone: in.Timezone, CSV: in.CSV, PDF: in.PDF, MemberIDs: in.MemberIDs, Enabled: in.Enabled == nil || *in.Enabled}
	if err := t.verifiedTargets(ctx, p, list, f.MemberIDs, nil); err != nil {
		return plan{}, err
	}
	if in.ID == 0 {
		return plan{tier: T2, orgID: orgID, summary: "Create the scheduled report “" + in.Name + "”",
			change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "create", Object: "scheduled_report", Label: in.Name,
				Fields: fieldsOf(nil, f)}, Requests: []approval.Request{{Method: http.MethodPost, Path: orgBase(orgID) + "/reports", Body: jsonBody(f)}}},
		}, nil
	}
	old, err := t.scheduledReportOf(ctx, p, orgID, in.ID)
	if err != nil {
		return plan{}, err
	}
	if in.Enabled == nil {
		f.Enabled = old.Enabled
	}
	patch := api.ReportPatch{Name: &f.Name, SiteIDs: &f.SiteIDs, Sections: &f.Sections, Period: &f.Period, SendHour: &f.SendHour,
		Timezone: &f.Timezone, CSV: &f.CSV, PDF: &f.PDF, MemberIDs: &f.MemberIDs, Enabled: &f.Enabled}
	return plan{tier: T2, orgID: orgID, summary: "Change the scheduled report “" + old.Name + "”",
		change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "update", Object: "scheduled_report", Label: old.Name,
			Fields: fieldsOf(old.ReportFields, f)}, Requests: []approval.Request{{Method: http.MethodPatch,
			Path: orgBase(orgID) + "/reports/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(patch)}}},
	}, nil
}

// DeleteScheduledReportInput is the argument of delete_scheduled_report.
type DeleteScheduledReportInput struct {
	ID int64 `json:"id" jsonschema:"The report (id from list_scheduled_reports)."`
	WriteOptions
}

func planDeleteScheduledReport(t tools, ctx context.Context, p authz.Principal, in DeleteScheduledReportInput) (plan, error) {
	old, err := t.scheduledReportOf(ctx, p, p.OrgID, in.ID)
	if err != nil {
		return plan{}, err
	}
	if _, err := t.sitesOf(ctx, p, authz.AlertsWrite, old.SiteIDs...); err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: old.OrgID, summary: "Delete the scheduled report “" + old.Name + "”",
		change: approval.Change{Perm: authz.AlertsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "scheduled_report",
			Label: old.Name, Fields: removed(old.ReportFields)}, Requests: []approval.Request{{Method: http.MethodDelete,
			Path: orgBase(old.OrgID) + "/reports/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Event webhooks

// SaveWebhookInput is the argument of save_webhook.
type SaveWebhookInput struct {
	ID        int64    `json:"id,omitempty" jsonschema:"Change this webhook; omit to create one."`
	SiteID    uint32   `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	ChannelID int64    `json:"channel_id" jsonschema:"A verified notification channel (list_notification_targets)."`
	Events    []string `json:"events" jsonschema:"1-4 of goal (goal reached), order, refund, error_group (new or back after being resolved)."`
	GoalIDs   []int64  `json:"goal_ids,omitempty" jsonschema:"goal: only these goals (list_goals); empty: every goal."`
	Enabled   *bool    `json:"enabled,omitempty" jsonschema:"false pauses it (default true)."`
	WriteOptions
}

type webhookDiff struct {
	ChannelID int64    `json:"channel_id"`
	Events    []string `json:"events"`
	GoalIDs   []int64  `json:"goal_ids"`
	Enabled   bool     `json:"enabled"`
}

// webhookOf finds event webhook id of site s as p sees it (GET /sites/{id}/webhooks).
func (t tools) webhookOf(ctx context.Context, p authz.Principal, s sites.Site, id int64) (notify.EventWebhook, error) {
	var r struct {
		Webhooks []notify.EventWebhook `json:"webhooks"`
	}
	if err := t.get(ctx, p, siteBase(s)+"/webhooks", &r); err != nil {
		return notify.EventWebhook{}, err
	}
	if i := slices.IndexFunc(r.Webhooks, func(w notify.EventWebhook) bool { return w.ID == id }); i >= 0 {
		return r.Webhooks[i], nil
	}
	return notify.EventWebhook{}, notFoundIn("webhook", id, "get_site_state")
}

func planWebhook(t tools, ctx context.Context, p authz.Principal, in SaveWebhookInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	if err := t.verifiedTargets(ctx, p, list, nil, []int64{in.ChannelID}); err != nil {
		return plan{}, err
	}
	after := webhookDiff{ChannelID: in.ChannelID, Events: in.Events, GoalIDs: nonNilIDs(in.GoalIDs), Enabled: in.Enabled == nil || *in.Enabled}
	if in.ID == 0 {
		return plan{tier: T2, orgID: s.OrgID, summary: "Create an event webhook of " + s.Name,
			change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "create", Object: "event_webhook", Label: s.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, after)}, Requests: []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/webhooks",
				Body: jsonBody(api.EventWebhookFields{ChannelID: in.ChannelID, Events: in.Events, GoalIDs: after.GoalIDs, Enabled: in.Enabled})}}},
		}, nil
	}
	old, err := t.webhookOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	if in.Enabled == nil {
		after.Enabled = old.Enabled
	}
	before := webhookDiff{ChannelID: old.ChannelID, Events: old.Events, GoalIDs: nonNilIDs(old.GoalIDs), Enabled: old.Enabled}
	return plan{tier: T2, orgID: s.OrgID, summary: "Change an event webhook of " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "update", Object: "event_webhook", Label: s.Name, SiteID: s.ID,
			Fields: fieldsOf(before, after)}, Requests: []approval.Request{{Method: http.MethodPatch,
			Path: siteBase(s) + "/webhooks/" + strconv.FormatInt(in.ID, 10), Body: jsonBody(api.EventWebhookPatch{ChannelID: &after.ChannelID,
				Events: &after.Events, GoalIDs: &after.GoalIDs, Enabled: &after.Enabled})}}},
	}, nil
}

func planDeleteWebhook(t tools, ctx context.Context, p authz.Principal, in DeleteAlertInput) (plan, error) {
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteID)
	if err != nil {
		return plan{}, err
	}
	s := list[0]
	old, err := t.webhookOf(ctx, p, s, in.ID)
	if err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete an event webhook of " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "event_webhook", Label: s.Name,
			SiteID: s.ID, Fields: removed(webhookDiff{ChannelID: old.ChannelID, Events: old.Events, GoalIDs: nonNilIDs(old.GoalIDs), Enabled: old.Enabled})},
			Requests: []approval.Request{{Method: http.MethodDelete, Path: siteBase(s) + "/webhooks/" + strconv.FormatInt(in.ID, 10)}}},
	}, nil
}

// ---- Test sends

// SendTestInput is the argument of send_test_notification.
type SendTestInput struct {
	Kind   string `json:"kind" jsonschema:"alert, webhook or scheduled_report."`
	ID     int64  `json:"id" jsonschema:"The alert's, webhook's or scheduled report's id."`
	SiteID uint32 `json:"site_id,omitempty" jsonschema:"alert and webhook: their website or app (site_id from list_sites)."`
	WriteOptions
}

func planSendTest(t tools, ctx context.Context, p authz.Principal, in SendTestInput) (plan, error) {
	type test struct {
		To []string `json:"to"`
	}
	ch := approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "send", Object: "test_message"}}
	switch in.Kind {
	case "alert", "webhook":
		list, err := t.sitesOf(ctx, p, authz.AlertsWrite, in.SiteID)
		if err != nil {
			return plan{}, err
		}
		s := list[0]
		var members, channels []int64
		path := siteBase(s) + "/alerts/" + strconv.FormatInt(in.ID, 10) + "/test"
		if in.Kind == "alert" {
			a, err := t.alertOf(ctx, p, s, in.ID)
			if err != nil {
				return plan{}, err
			}
			members, channels, ch.Diff.Label = a.Channels.MemberIDs, a.Channels.ChannelIDs, a.Name
		} else {
			w, err := t.webhookOf(ctx, p, s, in.ID)
			if err != nil {
				return plan{}, err
			}
			channels, ch.Diff.Label, path = []int64{w.ChannelID}, s.Name, siteBase(s)+"/webhooks/"+strconv.FormatInt(in.ID, 10)+"/test"
		}
		if err := t.verifiedTargets(ctx, p, list, members, channels); err != nil {
			return plan{}, err
		}
		to := test{}
		for _, id := range members {
			to.To = append(to.To, "member "+strconv.FormatInt(id, 10))
		}
		for _, id := range channels {
			to.To = append(to.To, "channel "+strconv.FormatInt(id, 10))
		}
		ch.Diff.SiteID, ch.Diff.Fields = s.ID, fieldsOf(nil, to)
		ch.Requests = []approval.Request{{Method: http.MethodPost, Path: path}}
		return plan{tier: T2, orgID: s.OrgID, summary: "Send a test of the " + in.Kind + " “" + ch.Diff.Label + "”", change: ch}, nil
	case "scheduled_report":
		r, err := t.scheduledReportOf(ctx, p, p.OrgID, in.ID)
		if err != nil {
			return plan{}, err
		}
		if _, err := t.sitesOf(ctx, p, authz.AlertsWrite, r.SiteIDs...); err != nil {
			return plan{}, err
		}
		ch.Diff.Label, ch.Diff.Fields = r.Name, fieldsOf(nil, test{To: []string{"the approver's own email address"}})
		ch.Requests = []approval.Request{{Method: http.MethodPost, Path: orgBase(r.OrgID) + "/reports/" + strconv.FormatInt(in.ID, 10) + "/test"}}
		return plan{tier: T2, orgID: r.OrgID, summary: "Send a test of the scheduled report “" + r.Name + "” to the approver", change: ch}, nil
	}
	return plan{}, errors.New("kind must be alert, webhook or scheduled_report")
}
