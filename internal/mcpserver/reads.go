package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Read parity with the UI (api-mcp-design §3): dashboards, alerts, scheduled reports, orders and subscriptions, each
// with the access check of the REST endpoint it mirrors (parity_test.go maps them).

// DashboardStore lists a site's dashboards (shared ones and the caller's private ones).
type DashboardStore interface {
	ListDashboards(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Dashboard, error)
}

// NotifyStore lists alerts and scheduled reports (notify.Store).
type NotifyStore interface {
	ListAlerts(ctx context.Context, orgID, siteID uint32) ([]notify.Alert, error)
	ListReports(ctx context.Context, orgID uint32) ([]notify.Report, error)
}

// SiteArg is the argument of the per-site list tools.
type SiteArg struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website, app or group (site_id from list_sites)."`
}

// DashboardsOutput is the result of list_dashboards.
type DashboardsOutput struct {
	Dashboards []sites.Dashboard `json:"dashboards"`
}

// Alert is an alert without its notification targets (recipients and channels stay in the UI).
type Alert struct {
	ID     int64  `json:"id"`
	SiteID uint32 `json:"site_id"`
	Name   string `json:"name"`
	notify.AlertRule
	Enabled     bool       `json:"enabled"`
	State       string     `json:"state"`
	LastValue   *float64   `json:"last_value"`
	LastPeriod  *time.Time `json:"last_period"`
	LastFiredAt *time.Time `json:"last_fired_at"`
}

// AlertsOutput is the result of list_alerts.
type AlertsOutput struct {
	Alerts []Alert `json:"alerts"`
}

// ScheduledReport is a scheduled email report without its recipients.
type ScheduledReport struct {
	ID         int64            `json:"id"`
	Name       string           `json:"name"`
	SiteIDs    []uint32         `json:"site_ids"`
	Sections   []notify.Section `json:"sections"`
	Period     string           `json:"period"`
	SendHour   int              `json:"send_hour"`
	Timezone   string           `json:"timezone"`
	Enabled    bool             `json:"enabled"`
	LastPeriod *time.Time       `json:"last_period"`
	LastSentAt *time.Time       `json:"last_sent_at"`
}

// ScheduledReportsOutput is the result of list_scheduled_reports.
type ScheduledReportsOutput struct {
	Reports []ScheduledReport `json:"reports"`
}

// PeriodArg is a website and a day range (orders, subscriptions).
type PeriodArg struct {
	SiteID   uint32 `json:"site_id" jsonschema:"The website or app (site_id from list_sites)."`
	From     string `json:"from" jsonschema:"First day YYYY-MM-DD, inclusive."`
	To       string `json:"to" jsonschema:"Last day YYYY-MM-DD, inclusive."`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone of the day boundaries; default the site's."`
}

// OrdersInput is the argument of list_orders.
type OrdersInput struct {
	PeriodArg
	Limit int `json:"limit,omitempty" jsonschema:"Max orders, newest first, 1-500 (default 50)."`
}

// OrdersOutput is the result of list_orders.
type OrdersOutput struct {
	Currency string           `json:"currency"`
	Orders   []semantic.Order `json:"orders"`
}

// SubscriptionsOutput is the result of get_subscriptions.
type SubscriptionsOutput struct {
	Currency string `json:"currency"`
	semantic.SubscriptionsReport
}

const (
	dashboardsDescription    = `List the dashboards of a site (shared ones and the token owner's private ones): id, name, visibility, site_id (null = offered on every site) and widgets. Each widget is a saved semantic query: type (kpi, timeseries, breakdown, map, goals, realtime, text), metrics, dimension (breakdown), limit, interval (timeseries), geo (map: country, or region for a country code) and title. To show a dashboard's figures, run each widget with query (kpi: the metrics as totals with compare_from/compare_to; timeseries: the metric with interval; breakdown: metrics by dimension with limit; goals: list_goals and goal:<id>:conversions; realtime: get_realtime). Names, titles and text widgets were written by organization members.`
	alertsDescription        = `List the alerts of a website or app: id, name, the rule (metric, filter in segment syntax, period hour/day/week, condition above/below/change_pct_up/change_pct_down/tracking_stopped/unusual/new_error_group, threshold, baseline_weeks, min_change), enabled, state (ok or firing), last_value and last_period (the latest evaluated period) and last_fired_at. Recipients and channels are not listed. Use it to answer "is anything alerting?" and to explain a firing alert with query or explain_change.`
	scheduledDescription     = `List the organization's scheduled email reports that cover only sites you can read: id, name, site_ids, sections (kpis: key figures with the change vs the previous period; top: the top rows of a dimension; each a semantic query of metrics and dimension), period (daily, weekly, monthly), send_hour and timezone, enabled, last_period and last_sent_at. Recipients are not listed. Reproduce a report's figures with query over its period.`
	ordersDescription        = `List the newest ecommerce orders of a website or app in a day range: order_id, time, revenue (grand total before refunds), subtotal, tax, shipping, discount, refunded, items (sku, name, category, price, quantity) and the original currency when the order was sent in another one; amounts in the site currency (currency). No visit or visitor data. For totals, products and categories use query (revenue, orders, products_sold by product_name, product_category).`
	subscriptionsDescription = `Subscription figures of a website or app in a day range, from the subscription events (subscription_started, trial_started, trial_converted, subscription_renewed, subscription_cancelled, subscription_refunded): new subscriptions, trials, trial conversions and trial-to-paid rate, renewals, cancellations and churn rate, revenue and refunds, and at the end of the range the active subscriptions and an MRR proxy; in total and per plan (amounts in the site currency, currency). No visit or visitor data. Plans are sent by the website or app.` + untrustedNote
)

func (t tools) addReads(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Dashboards != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "list_dashboards", Title: "List dashboards", Annotations: ann, Description: dashboardsDescription}, t.listDashboards)
	}
	if t.o.Notify != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "list_alerts", Title: "List alerts", Annotations: ann, Description: alertsDescription}, t.listAlerts)
		mcp.AddTool(srv, &mcp.Tool{Name: "list_scheduled_reports", Title: "List scheduled reports", Annotations: ann, Description: scheduledDescription}, t.listScheduledReports)
	}
	if t.o.Orders != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "list_orders", Title: "List ecommerce orders", Annotations: ann, Description: ordersDescription}, t.listOrders)
	}
	if t.o.Subscriptions != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "get_subscriptions", Title: "Subscriptions report", Annotations: ann, Description: subscriptionsDescription}, t.getSubscriptions)
	}
}

// listDashboards mirrors GET /api/v1/dashboards (stats:read on the site).
func (t tools) listDashboards(ctx context.Context, req *mcp.CallToolRequest, in SiteArg) (*mcp.CallToolResult, DashboardsOutput, error) {
	p, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, DashboardsOutput{}, err
	}
	ds, err := t.o.Dashboards.ListDashboards(ctx, list[0].OrgID, in.SiteID, api.SegmentOwner(p))
	if err != nil {
		slog.ErrorContext(ctx, "list dashboards", "err", err)
		return nil, DashboardsOutput{}, errors.New("could not list dashboards")
	}
	if ds == nil {
		ds = []sites.Dashboard{}
	}
	out := DashboardsOutput{Dashboards: ds}
	tr, err := untrustedResult(out, []string{"name", "widgets.title", "widgets.text"}) // written by org members
	return tr, out, err
}

// listAlerts mirrors GET /api/v1/sites/{id}/alerts (stats:read on the site).
func (t tools) listAlerts(ctx context.Context, req *mcp.CallToolRequest, in SiteArg) (*mcp.CallToolResult, AlertsOutput, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, AlertsOutput{}, err
	}
	as, err := t.o.Notify.ListAlerts(ctx, list[0].OrgID, in.SiteID)
	if err != nil {
		slog.ErrorContext(ctx, "list alerts", "err", err)
		return nil, AlertsOutput{}, errors.New("could not list alerts")
	}
	out := AlertsOutput{Alerts: make([]Alert, len(as))}
	for i, a := range as {
		out.Alerts[i] = Alert{ID: a.ID, SiteID: a.SiteID, Name: a.Name, AlertRule: a.AlertRule, Enabled: a.Enabled, State: a.State,
			LastValue: a.LastValue, LastPeriod: a.LastPeriod, LastFiredAt: a.LastFiredAt}
	}
	tr, err := untrustedResult(out, []string{"name", "filter"})
	return tr, out, err
}

// listScheduledReports mirrors GET /api/v1/orgs/{id}/reports: the reports whose every (existing) site the caller
// may read (stats:read).
func (t tools) listScheduledReports(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, ScheduledReportsOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, ScheduledReportsOutput{}, err
	}
	rs, err := t.o.Notify.ListReports(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "list scheduled reports", "err", err)
		return nil, ScheduledReportsOutput{}, errors.New("could not list scheduled reports")
	}
	out := ScheduledReportsOutput{Reports: []ScheduledReport{}}
	for _, r := range rs {
		list, err := t.o.Sites.SitesByIDs(ctx, r.SiteIDs)
		if err != nil {
			slog.ErrorContext(ctx, "load sites", "err", err)
			return nil, ScheduledReportsOutput{}, errors.New("could not check site access")
		}
		ok := true
		for _, s := range list {
			ok = ok && s.OrgID == r.OrgID && authz.Decide(p, authz.StatsRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed()
		}
		if ok {
			out.Reports = append(out.Reports, ScheduledReport{ID: r.ID, Name: r.Name, SiteIDs: r.SiteIDs, Sections: r.Sections,
				Period: r.Period, SendHour: r.SendHour, Timezone: r.Timezone, Enabled: r.Enabled, LastPeriod: r.LastPeriod, LastSentAt: r.LastSentAt})
		}
	}
	tr, err := untrustedResult(out, []string{"name", "sections.title"})
	return tr, out, err
}

// website authorizes stats:read on one website or app and fills in the default timezone and the required range.
func (t tools) website(ctx context.Context, req *mcp.CallToolRequest, in *PeriodArg, what string) (sites.Site, error) {
	_, s, _, err := t.websiteScope(ctx, req, in.SiteID, what)
	if err != nil {
		return s, err
	}
	if in.From == "" || in.To == "" {
		return s, errors.New("from and to are required (YYYY-MM-DD)")
	}
	if in.Timezone == "" {
		in.Timezone = s.Timezone
	}
	return s, nil
}

// listOrders mirrors GET /api/v1/sites/{id}/orders (stats:read on the site).
func (t tools) listOrders(ctx context.Context, req *mcp.CallToolRequest, in OrdersInput) (*mcp.CallToolResult, OrdersOutput, error) {
	s, err := t.website(ctx, req, &in.PeriodArg, "orders")
	if err != nil {
		return nil, OrdersOutput{}, err
	}
	orders, err := t.o.Orders(ctx, s.OrgID, s.ID, semantic.OrdersQuery{From: in.From, To: in.To, Timezone: in.Timezone, Limit: in.Limit})
	if err != nil {
		return nil, OrdersOutput{}, reportError(ctx, "orders", err)
	}
	out := OrdersOutput{Currency: s.Currency, Orders: make([]semantic.Order, len(orders))}
	for i, o := range orders { // order ids and items are sent by the website or app
		o.OrderID = clean(o.OrderID)
		o.Items = append([]semantic.OrderItem{}, o.Items...)
		for j := range o.Items {
			it := &o.Items[j]
			it.SKU, it.Name, it.Category = clean(it.SKU), clean(it.Name), clean(it.Category)
		}
		out.Orders[i] = o
	}
	tr, err := untrustedResult(out, []string{"orders.order_id", "orders.items.sku", "orders.items.name", "orders.items.category"})
	return tr, out, err
}

// getSubscriptions mirrors GET /api/v1/sites/{id}/subscriptions (stats:read on the site).
func (t tools) getSubscriptions(ctx context.Context, req *mcp.CallToolRequest, in PeriodArg) (*mcp.CallToolResult, SubscriptionsOutput, error) {
	s, err := t.website(ctx, req, &in, "subscriptions")
	if err != nil {
		return nil, SubscriptionsOutput{}, err
	}
	rep, err := t.o.Subscriptions(ctx, s.OrgID, s.ID, semantic.SubscriptionsQuery{From: in.From, To: in.To, Timezone: in.Timezone})
	if err != nil {
		return nil, SubscriptionsOutput{}, reportError(ctx, "subscriptions", err)
	}
	out := SubscriptionsOutput{Currency: s.Currency, SubscriptionsReport: *rep}
	out.Plans = append([]semantic.SubscriptionFigures{}, rep.Plans...)
	for i := range out.Plans {
		out.Plans[i].Plan = clean(out.Plans[i].Plan)
	}
	tr, err := untrustedResult(out, []string{"plans.plan"})
	return tr, out, err
}
