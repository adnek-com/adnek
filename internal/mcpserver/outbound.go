package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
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
// What they send must be data the client may read itself: the caller's denied data classes (concept §6.4) apply to
// the metrics, dimensions, conditions and events (checkSends). The approver's diff names every destination.
//
// New destinations (channels, addresses) and share links have no tool (T3): the error names the settings page.

const outboundNote = " Sends only to existing, verified destinations (list_notification_targets): members with a verified " +
	"email who can read the site, and notification channels a person verified with a test in adnek; new destinations " +
	"are added in the web UI only. What it sends must be data this connection may read (its denied data classes apply). " +
	"Needs alerts:write and a person's approval in adnek (T2)." + writeNote

const (
	listTargetsDescription = "The destinations alerts, scheduled reports and webhooks of a site may send to over MCP: members " +
		"(user_id, masked email, name only with members:read; verified: a verified email address and read access to the site) and notification channels (id, name, " +
		"kind, verified: a person sent a successful test from adnek). Only verified ones can be used; new ones are added at settings_url. Needs alerts:write."
	saveAlertDescription = "Create an alert of a site, or change one (id from list_alerts): it watches one metric per complete hour, day " +
		"or week (or tracking_stopped, unusual, new_error_group) and notifies its members and channels when the condition starts and stops to hold." + outboundNote
	deleteAlertDescription     = "Delete an alert of a site (id from list_alerts) with its delivery log. Needs alerts:write and a person's approval in adnek (T2)." + writeNote
	saveReportsDescription     = "Create a scheduled email report of one or more sites, or change one (id from list_scheduled_reports): sections of key figures and top lists, sent daily, weekly or monthly to members." + outboundNote
	deleteScheduledDescription = "Delete a scheduled report (id from list_scheduled_reports). Needs alerts:write on all its sites and a person's approval in adnek (T2)." + writeNote
	saveWebhookDescription     = "Create an event webhook of a site, or change one (id from the site's webhooks): a verified notification channel receives goal reached, orders, refunds or new error groups as they happen." + outboundNote
	deleteWebhookDescription   = "Delete an event webhook of a site. Needs alerts:write and a person's approval in adnek (T2)." + writeNote
	sendTestDescription        = "Send a test now: of an alert to all its members and channels, of an event webhook to its channel, or of a scheduled report to " +
		"the email of the person who approves it. Every destination must be verified. get_approval reports each delivery's kind, status and error, never its recipient." + outboundNote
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
	Name     string `json:"name,omitempty" jsonschema:"Only when you may read the members (members:read, as list_members)."`
	Email    string `json:"email" jsonschema:"Masked, e.g. a***@example.com."`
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
	out := NotificationTargetsOutput{Members: []TargetMember{}, Channels: []TargetChannel{}, SettingsURL: t.uiURL("/settings/channels")}
	ts, err := t.targets(ctx, p, list)
	if err != nil {
		return nil, out, err
	}
	for _, m := range ts.recipients[0] {
		tm := TargetMember{UserID: m.UserID, Email: iam.MaskEmail(m.Email), Verified: m.Verified}
		if ts.names {
			tm.Name = m.Name
		}
		out.Members = append(out.Members, tm)
	}
	for _, c := range ts.channels {
		out.Channels = append(out.Channels, TargetChannel{ID: c.ID, Name: c.Name, Kind: c.Kind, Verified: c.VerifiedAt != nil})
	}
	return nil, out, nil
}

// targetSet are the destinations of some sites as p sees them: the members who may receive notifications of each site
// (as the REST API lists them for p) and the org's channels. Diffs name members by name only when p may read the
// members (members:read, as list_members), else by masked email, and channels by name, kind and host.
type targetSet struct {
	recipients [][]api.Recipient // per site
	channels   []notify.Channel
	names      bool
}

func (t tools) targets(ctx context.Context, p authz.Principal, ss []sites.Site) (targetSet, error) {
	if len(ss) == 0 {
		return targetSet{}, errors.New("no website or app")
	}
	ts := targetSet{names: authz.Decide(p, authz.MembersRead, authz.Org(ss[0].OrgID)).Allowed()}
	for _, s := range ss {
		var r struct {
			Recipients []api.Recipient `json:"recipients"`
		}
		if err := t.get(ctx, p, orgBase(s.OrgID)+"/notification-recipients?site_id="+strconv.FormatUint(uint64(s.ID), 10), &r); err != nil {
			return ts, err
		}
		ts.recipients = append(ts.recipients, r.Recipients)
	}
	var r struct {
		Channels []notify.Channel `json:"channels"`
	}
	err := t.get(ctx, p, orgBase(ss[0].OrgID)+"/notification-channels", &r)
	ts.channels = r.Channels
	return ts, err
}

// verify checks that every member is a verified recipient of every site of ss (the sites ts was loaded for) and every
// channel a verified channel of their org (concept §7: existing, verified destinations only).
func (ts targetSet) verify(t tools, ss []sites.Site, members, channels []int64) error {
	for i, s := range ss {
		for _, id := range members {
			if !slices.ContainsFunc(ts.recipients[i], func(r api.Recipient) bool { return r.UserID == id && r.Verified }) {
				return deniedError(fmt.Sprintf("member %d is not a member with a verified email address who can read %s: AI clients send "+
					"only to existing, verified destinations (list_notification_targets); a person adds others at %s", id, s.Name, t.uiURL("/settings/members")))
			}
		}
	}
	for _, id := range channels {
		i := slices.IndexFunc(ts.channels, func(c notify.Channel) bool { return c.ID == id })
		if i < 0 || ts.channels[i].VerifiedAt == nil {
			return deniedError(fmt.Sprintf("channel %d is not a verified notification channel of this organization: AI clients send only "+
				"to channels a person verified with a test in adnek (list_notification_targets); new channels and tests at %s", id, t.uiURL("/settings/channels")))
		}
	}
	return nil
}

// targets are recipients in a diff: their labels as the requester may see them and, item by item, their refs
// ("member:<user id>", "channel:<id>"), which the approval page names again with the viewer's own rights
// (approval.Field; fieldsOf splits them).
type targets struct {
	labels []string
	refs   []string
}

func (a targets) add(b targets) targets {
	return targets{append(slices.Clone(a.labels), b.labels...), append(slices.Clone(a.refs), b.refs...)}
}

func (a *targets) push(label, ref string) {
	a.labels, a.refs = append(a.labels, label), append(a.refs, ref)
}

// members names member ids for a diff; ids no site lists stay "member <id>".
func (ts targetSet) members(ids []int64) targets {
	out := targets{labels: []string{}, refs: []string{}}
	for _, id := range ids {
		label := "member " + strconv.FormatInt(id, 10)
		for _, rs := range ts.recipients {
			if i := slices.IndexFunc(rs, func(r api.Recipient) bool { return r.UserID == id }); i >= 0 {
				label = iam.MaskEmail(rs[i].Email)
				if ts.names && rs[i].Name != "" {
					label = rs[i].Name + " (" + label + ")"
				}
				break
			}
		}
		out.push(label, "member:"+strconv.FormatInt(id, 10))
	}
	return out
}

// channelNames names channel ids for a diff, "name (kind, host)"; unknown ids stay "channel <id>".
func (ts targetSet) channelNames(ids []int64) targets {
	out := targets{labels: []string{}, refs: []string{}}
	for _, id := range ids {
		label := "channel " + strconv.FormatInt(id, 10)
		if i := slices.IndexFunc(ts.channels, func(c notify.Channel) bool { return c.ID == id }); i >= 0 {
			c := ts.channels[i]
			label = c.Name + " (" + c.Kind + ", " + c.Host + ")"
		}
		out.push(label, "channel:"+strconv.FormatInt(id, 10))
	}
	return out
}

// classError refuses an outbound change whose content is data of a class the requester may not read over MCP. The
// Replanner reports it like the requester's other restrictions (the approval stays open), not as stale.
type classError struct{ deniedError }

func (e classError) Unwrap() error { return e.deniedError }

// checkSends refuses an outbound configuration that would send data of a class p's organization or credential denies
// over MCP (concept §6.4): an alert, scheduled report or webhook sends it out of adnek on the client's behalf, so what
// the client may not read it may not send either. q holds the metrics, dimensions and filters it sends, implied the
// classes of its condition or events. The classes reach the call's mcp.tool_called entry.
func (t tools) checkSends(ctx context.Context, p authz.Principal, orgID uint32, what string, q semantic.Query, implied ...string) error {
	classes := slices.Clone(implied)
	for _, c := range []string{semantic.ClassVisitor, semantic.ClassCommerce, semantic.ClassErrorText} {
		if t.o.Catalog.CheckClasses(semantic.Scope{OrgID: orgID, DeniedClasses: []string{c}}, q) != nil {
			classes = append(classes, c)
		}
	}
	if slices.ContainsFunc(q.Metrics, func(m string) bool { return strings.HasPrefix(m, "calc:") }) && t.o.CalcMetrics != nil {
		list, err := t.o.CalcMetrics.ListCalculatedMetrics(ctx, orgID)
		if err != nil {
			slog.ErrorContext(ctx, "list calculated metrics", "err", err)
			return unavailable("could not read the calculated metrics")
		}
		for _, m := range semantic.CalculatedMetrics(list) {
			if slices.Contains(q.Metrics, m.ID) {
				classes = append(classes, m.Class)
			}
		}
	}
	semantic.CostOf(ctx).AddClasses(classes...)
	denied := p.DeniedClasses(orgID)
	if p.Agent != nil { // approving: the requester's restrictions
		denied = append(denied, p.Agent.DeniedClasses(orgID)...)
	}
	for _, c := range classes {
		if slices.Contains(denied, c) {
			return classError{deniedError(fmt.Sprintf("%s would send %s data out of adnek, which this organization or connection does not "+
				"allow over MCP; leave it out, or %s", what, c, policyHint))}
		}
	}
	return nil
}

// alertSends is what an alert rule sends: its metric and filter; new_error_group the error groups' text,
// tracking_stopped only that events stopped.
func alertSends(cat *semantic.Catalog, r notify.AlertRule) (semantic.Query, []string, error) {
	fs, err := notify.Filters(cat, r.Filter)
	if err != nil {
		return semantic.Query{}, nil, err
	}
	q := semantic.Query{Filters: fs}
	switch r.Condition {
	case notify.NewErrorGroup:
		return q, []string{semantic.ClassErrorText}, nil
	case notify.TrackingStopped:
		return q, nil, nil
	}
	q.Metrics = []string{r.Metric}
	return q, nil, nil
}

// reportSends is what a scheduled report sends: the metrics and dimensions of its sections.
func reportSends(sections []notify.Section) semantic.Query {
	var q semantic.Query
	for _, s := range sections {
		q.Metrics = append(q.Metrics, s.Metrics...)
		if s.Dimension != "" {
			q.Dimensions = append(q.Dimensions, s.Dimension)
		}
	}
	return q
}

// webhookSends are the classes an event webhook of site s sends (concept §12): goal.reached carries one visit's channel,
// referrer, UTM, country, device and page (visitor) and the goal's value (commerce when a goal it covers, goalIDs or
// every goal of the site, has one or takes the event's); orders and refunds are commerce, new error groups their text.
// ponytail: the site's goals as of planning; a valued goal a person adds later to an all-goals webhook is not re-checked.
func (t tools) webhookSends(ctx context.Context, s sites.Site, events []string, goalIDs []int64) ([]string, error) {
	var out []string
	for _, e := range events {
		switch e {
		case notify.EventGoal:
			out = append(out, semantic.ClassVisitor)
			if t.o.Goals == nil {
				out = append(out, semantic.ClassCommerce) // cannot tell: assume values
				continue
			}
			gs, err := t.o.Goals.ListGoalsBySite(ctx, s.OrgID, s.ID)
			if err != nil {
				slog.ErrorContext(ctx, "list goals", "err", err)
				return nil, unavailable("could not read the goals")
			}
			if slices.ContainsFunc(gs, func(g sites.Goal) bool {
				return (len(goalIDs) == 0 || slices.Contains(goalIDs, g.ID)) && (g.Value != nil || g.ValueMode == sites.ValueEvent)
			}) {
				out = append(out, semantic.ClassCommerce)
			}
		case notify.EventOrder, notify.EventRefund:
			out = append(out, semantic.ClassCommerce)
		case notify.EventErrorGroup:
			out = append(out, semantic.ClassErrorText)
		}
	}
	return out, nil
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
	Members  targets `json:"members"`
	Channels targets `json:"channels"`
	Enabled  bool    `json:"enabled"`
}

func (ts targetSet) alertDiff(a notify.Alert) alertDiff {
	return alertDiff{Name: a.Name, AlertRule: a.AlertRule, Members: ts.members(a.Channels.MemberIDs),
		Channels: ts.channelNames(a.Channels.ChannelIDs), Enabled: a.Enabled}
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
	q, implied, err := alertSends(t.o.Catalog, rule)
	if err == nil {
		err = t.checkSends(ctx, p, s.OrgID, "this alert", q, implied...)
	}
	if err != nil {
		return plan{}, err
	}
	ts, err := t.targets(ctx, p, list)
	if err != nil {
		return plan{}, err
	}
	after := notify.Alert{Name: in.Name, AlertRule: rule, Channels: notify.Targets{MemberIDs: nonNilIDs(in.MemberIDs),
		ChannelIDs: nonNilIDs(in.ChannelIDs)}, Enabled: in.Enabled == nil || *in.Enabled}
	change := approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "create", Object: "alert", Label: in.Name, SiteID: s.ID}}
	summary := "Create the alert “" + in.Name + "” on " + s.Name
	if in.ID == 0 {
		change.Diff.Fields = fieldsOf(nil, ts.alertDiff(after))
		change.Requests = []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/alerts", Body: jsonBody(api.AlertFields{
			Name: in.Name, AlertRule: rule, Channels: after.Channels, Enabled: in.Enabled})}}
	} else {
		old, err := t.alertOf(ctx, p, s, in.ID)
		if err != nil {
			return plan{}, err
		}
		if in.MemberIDs == nil {
			after.Channels.MemberIDs = nonNilIDs(old.Channels.MemberIDs)
		}
		if in.ChannelIDs == nil {
			after.Channels.ChannelIDs = nonNilIDs(old.Channels.ChannelIDs)
		}
		if in.Enabled == nil {
			after.Enabled = old.Enabled
		}
		change.Diff.Action, change.Diff.Label, change.Diff.Fields = "update", old.Name, fieldsOf(ts.alertDiff(old), ts.alertDiff(after))
		change.Requests = []approval.Request{{Method: http.MethodPatch, Path: siteBase(s) + "/alerts/" + strconv.FormatInt(in.ID, 10),
			Body: jsonBody(api.AlertPatch{Name: &in.Name, Metric: &rule.Metric, Filter: &rule.Filter, Period: &rule.Period,
				Condition: &rule.Condition, Threshold: &rule.Threshold, BaselineWeeks: &rule.BaselineWeeks, MinChange: &rule.MinChange,
				Channels: &after.Channels, Enabled: &after.Enabled})}}
		summary = "Change the alert “" + old.Name + "” on " + s.Name
	}
	if err := ts.verify(t, list, after.Channels.MemberIDs, after.Channels.ChannelIDs); err != nil {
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
	ts, err := t.targets(ctx, p, list)
	if err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete the alert “" + old.Name + "” on " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "alert", Label: old.Name,
			SiteID: s.ID, Fields: removed(ts.alertDiff(old))}, Requests: []approval.Request{{Method: http.MethodDelete,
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

// scheduledDiff is a scheduled report as the approver sees it: its recipients named.
type scheduledDiff struct {
	notify.ReportFields
	Members targets `json:"members"`
}

func (ts targetSet) reportDiff(f notify.ReportFields) scheduledDiff {
	members := ts.members(f.MemberIDs)
	f.MemberIDs = nil
	return scheduledDiff{ReportFields: f, Members: members}
}

func orgBase(orgID uint32) string { return "/api/v1/orgs/" + strconv.FormatUint(uint64(orgID), 10) }

// scheduledReportOf finds scheduled report id as p sees it (GET /orgs/{id}/reports).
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
	if err := t.checkSends(ctx, p, orgID, "this scheduled report", reportSends(in.Sections)); err != nil {
		return plan{}, err
	}
	f := notify.ReportFields{Name: in.Name, SiteIDs: in.SiteIDs, Sections: in.Sections, Period: in.Period, SendHour: in.SendHour,
		Timezone: in.Timezone, CSV: in.CSV, PDF: in.PDF, MemberIDs: in.MemberIDs, Enabled: in.Enabled == nil || *in.Enabled}
	ts, err := t.targets(ctx, p, list)
	if err == nil {
		err = ts.verify(t, list, f.MemberIDs, nil)
	}
	if err != nil {
		return plan{}, err
	}
	if in.ID == 0 {
		return plan{tier: T2, orgID: orgID, summary: "Create the scheduled report “" + in.Name + "”",
			change: approval.Change{Perm: authz.AlertsWrite, SiteIDs: in.SiteIDs, Diff: approval.Diff{Action: "create", Object: "scheduled_report",
				Label: in.Name, Fields: fieldsOf(nil, ts.reportDiff(f))}, Requests: []approval.Request{{Method: http.MethodPost,
				Path: orgBase(orgID) + "/reports", Body: jsonBody(f)}}},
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
	siteIDs := slices.Clone(in.SiteIDs) // the REST API checks the report's sites before and after
	for _, id := range old.SiteIDs {
		if !slices.Contains(siteIDs, id) {
			siteIDs = append(siteIDs, id)
		}
	}
	return plan{tier: T2, orgID: orgID, summary: "Change the scheduled report “" + old.Name + "”",
		change: approval.Change{Perm: authz.AlertsWrite, SiteIDs: siteIDs, Diff: approval.Diff{Action: "update", Object: "scheduled_report",
			Label: old.Name, Fields: fieldsOf(ts.reportDiff(old.ReportFields), ts.reportDiff(f))}, Requests: []approval.Request{{Method: http.MethodPatch,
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
	list, err := t.sitesOf(ctx, p, authz.AlertsWrite, old.SiteIDs...)
	if err != nil {
		return plan{}, err
	}
	ts, err := t.targets(ctx, p, list)
	if err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: old.OrgID, summary: "Delete the scheduled report “" + old.Name + "”",
		change: approval.Change{Perm: authz.AlertsWrite, SiteIDs: old.SiteIDs, Destructive: true, Diff: approval.Diff{Action: "delete",
			Object: "scheduled_report", Label: old.Name, Fields: removed(ts.reportDiff(old.ReportFields))}, Requests: []approval.Request{{
			Method: http.MethodDelete, Path: orgBase(old.OrgID) + "/reports/" + strconv.FormatInt(in.ID, 10)}}},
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
	Channel targets  `json:"channel"`
	Events  []string `json:"events"`
	GoalIDs []int64  `json:"goal_ids"`
	Enabled bool     `json:"enabled"`
}

func (ts targetSet) webhookDiff(w notify.EventWebhook) webhookDiff {
	return webhookDiff{Channel: ts.channelNames([]int64{w.ChannelID}), Events: w.Events, GoalIDs: nonNilIDs(w.GoalIDs), Enabled: w.Enabled}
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
	classes, err := t.webhookSends(ctx, s, in.Events, in.GoalIDs)
	if err == nil {
		err = t.checkSends(ctx, p, s.OrgID, "this webhook", semantic.Query{}, classes...)
	}
	if err != nil {
		return plan{}, err
	}
	ts, err := t.targets(ctx, p, list)
	if err == nil {
		err = ts.verify(t, list, nil, []int64{in.ChannelID})
	}
	if err != nil {
		return plan{}, err
	}
	after := notify.EventWebhook{ChannelID: in.ChannelID, Events: in.Events, GoalIDs: nonNilIDs(in.GoalIDs), Enabled: in.Enabled == nil || *in.Enabled}
	if in.ID == 0 {
		return plan{tier: T2, orgID: s.OrgID, summary: "Create an event webhook of " + s.Name,
			change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "create", Object: "event_webhook", Label: s.Name, SiteID: s.ID,
				Fields: fieldsOf(nil, ts.webhookDiff(after))}, Requests: []approval.Request{{Method: http.MethodPost, Path: siteBase(s) + "/webhooks",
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
	return plan{tier: T2, orgID: s.OrgID, summary: "Change an event webhook of " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Diff: approval.Diff{Action: "update", Object: "event_webhook", Label: s.Name, SiteID: s.ID,
			Fields: fieldsOf(ts.webhookDiff(old), ts.webhookDiff(after))}, Requests: []approval.Request{{Method: http.MethodPatch,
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
	ts, err := t.targets(ctx, p, list)
	if err != nil {
		return plan{}, err
	}
	return plan{tier: T2, orgID: s.OrgID, summary: "Delete an event webhook of " + s.Name,
		change: approval.Change{Perm: authz.AlertsWrite, Destructive: true, Diff: approval.Diff{Action: "delete", Object: "event_webhook", Label: s.Name,
			SiteID: s.ID, Fields: removed(ts.webhookDiff(old))},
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
		To targets `json:"to"`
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
			q, implied, err := alertSends(t.o.Catalog, a.AlertRule)
			if err == nil {
				err = t.checkSends(ctx, p, s.OrgID, "this alert", q, implied...)
			}
			if err != nil {
				return plan{}, err
			}
			members, channels, ch.Diff.Label = a.Channels.MemberIDs, a.Channels.ChannelIDs, a.Name
		} else {
			w, err := t.webhookOf(ctx, p, s, in.ID)
			if err != nil {
				return plan{}, err
			}
			classes, err := t.webhookSends(ctx, s, w.Events, w.GoalIDs)
			if err == nil {
				err = t.checkSends(ctx, p, s.OrgID, "this webhook", semantic.Query{}, classes...)
			}
			if err != nil {
				return plan{}, err
			}
			channels, ch.Diff.Label, path = []int64{w.ChannelID}, s.Name, siteBase(s)+"/webhooks/"+strconv.FormatInt(in.ID, 10)+"/test"
		}
		ts, err := t.targets(ctx, p, list)
		if err == nil {
			err = ts.verify(t, list, members, channels)
		}
		if err != nil {
			return plan{}, err
		}
		ch.Diff.SiteID, ch.Diff.Fields = s.ID, fieldsOf(nil, test{To: ts.members(members).add(ts.channelNames(channels))})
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
		if err := t.checkSends(ctx, p, r.OrgID, "this scheduled report", reportSends(r.Sections)); err != nil {
			return plan{}, err
		}
		ch.Diff.Label, ch.Diff.Fields, ch.SiteIDs = r.Name, fieldsOf(nil, test{To: targets{labels: []string{"the approver's own email address"}}}), r.SiteIDs
		ch.Requests = []approval.Request{{Method: http.MethodPost, Path: orgBase(r.OrgID) + "/reports/" + strconv.FormatInt(in.ID, 10) + "/test"}}
		return plan{tier: T2, orgID: r.OrgID, summary: "Send a test of the scheduled report “" + r.Name + "” to the approver", change: ch}, nil
	}
	return plan{}, errors.New("kind must be alert, webhook or scheduled_report")
}
