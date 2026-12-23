package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

// The tool registry (MCP concept §4.1): every tool is one ToolSpec in registry. Registration (newServer), the
// permission filter of tools/list (filterTools), the insufficient_scope step-up (scopeGate), the annotations, the
// untrusted-data marking of results and the mcp.tool_called audit entry all read it, and registry_test.go checks it.

// DataClass is the kind of data a tool reads (concept §6.4). The audit records it; a class the org
// (mcp_deny_classes) or the credential (deny_classes) denies hides the tool (restrictions.go).
type DataClass string

const (
	ClassAggregate DataClass = semantic.ClassAggregate // metrics and breakdowns, configuration
	ClassVisitor   DataClass = semantic.ClassVisitor   // single visits, visitor profiles, recordings
	ClassCommerce  DataClass = semantic.ClassCommerce  // orders, subscriptions, revenue
	ClassErrorText DataClass = semantic.ClassErrorText // error messages and stack traces
)

// Tier is how a call is released (concept §6.7): T0 runs directly, T1 needs a confirmation, T2 a human approval in
// adnek, T3 exists only in the web UI.
type Tier int

const (
	T0 Tier = iota
	T1
	T2
	T3
)

// Toolset groups tools for clients that offer a subset (concept §7).
type Toolset string

const (
	ToolsetReporting Toolset = "reporting"
	ToolsetState     Toolset = "state"
	ToolsetConfig    Toolset = "config"
	ToolsetTracking  Toolset = "tracking"
	ToolsetInsights  Toolset = "insights"
	ToolsetAgent     Toolset = "agent"
)

// ToolSpec describes one tool.
type ToolSpec struct {
	Name, Title, Description string
	Perm                     authz.Permission // = OAuth scope: tools/list filter and step-up
	Class                    DataClass
	Tier                     Tier
	Toolset                  Toolset
	// Annotations are hints for the client's UI, never a security boundary (the org's MCP scope ceiling and the role
	// decide, through Perm). ReadOnlyHint false makes a write tool: its arguments are logged, redacted (Redact).
	Annotations mcp.ToolAnnotations
	EmbedOK     bool   // offered on /mcp/embed (embed.go): only tools whose queries all run through Engine.Run (row filter)
	Phase       string // concept phase that shipped the tool
	// Untrusted are the result paths that carry text sent by visitors (or written by org members): the result gets
	// the marked untrusted-data block with these as _meta io.adnek/untrusted_columns. A path names a field anywhere
	// in the result ("name"), a qualified field ("orders.items.sku") or a whole subtree ("experiments").
	Untrusted []string
	// Trusted are the other string result paths (codes, ids, dates, enums), so TestUntrustedMarked notices new ones.
	Trusted []string
	// Redact are the arguments a write tool's mcp.tool_called entry keeps out (free text).
	Redact []string
	// App links the interactive chart app (uiapp.go) in the tool's _meta.ui, for hosts that support MCP Apps.
	App bool
	// Offered reports whether the server has the tool's dependencies; nil: always.
	Offered func(Options) bool
	// anyOf (apply_config_plan, set in init): the tool is usable with any of these permissions instead of Perm alone;
	// each change it makes still needs its own.
	anyOf []authz.Permission
	// single: only as its own call, never a step of apply_config_plan or a change of propose (request_ingest_token:
	// one approval creates one secret, shown once).
	single bool
	bind   binder
}

// write reports whether the tool changes data.
func (s *ToolSpec) write() bool { return !s.Annotations.ReadOnlyHint }

// perms are the permissions that make the tool usable (tools/list, get_access): Perm, or any of anyOf.
func (s *ToolSpec) perms() []authz.Permission {
	if s.anyOf != nil {
		return s.anyOf
	}
	return []authz.Permission{s.Perm}
}

// needs are the permissions a call of s with args needs: Perm, or for apply_config_plan those of its changes (the
// OAuth step-up asks for them).
func (s *ToolSpec) needs(args json.RawMessage) []authz.Permission {
	if s.anyOf == nil {
		return []authz.Permission{s.Perm}
	}
	var in struct {
		Plan []struct {
			Tool string `json:"tool"`
		} `json:"plan"`
	}
	_ = json.Unmarshal(args, &in) // invalid arguments fail in the tool
	var out []authz.Permission
	for _, st := range in.Plan {
		if c := specs[st.Tool]; planTool(c) && !slices.Contains(out, c.Perm) {
			out = append(out, c.Perm)
		}
	}
	return out
}

// binder registers a typed handler; In and Out give the input and output JSON schemas (inferred by the SDK).
type binder struct {
	in, out reflect.Type
	add     func(t tools, srv *mcp.Server, s *ToolSpec)
	plan    planner // write tools (writes.go): plans a change from raw arguments, for propose
	// read runs a read tool's handler on the raw arguments of req and returns its structured result, for the resources
	// that mirror the tool (resources.go).
	read func(t tools, ctx context.Context, req *mcp.CallToolRequest) (any, error)
}

// bind wraps a handler method: the strings at ToolSpec.Untrusted paths are cleaned and the result is marked untrusted
// (unless the handler built its own result, as query does, which cleans and marks its columns itself), and the row
// count reaches the mcp.tool_called audit entry.
func bind[In, Out any](h func(tools, context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, Out, error)) binder {
	read := func(t tools, ctx context.Context, req *mcp.CallToolRequest) (any, error) {
		var in In
		if err := json.Unmarshal(req.Params.Arguments, &in); err != nil {
			return nil, err
		}
		_, out, err := h(t, ctx, req, in)
		return out, err
	}
	return binder{in: reflect.TypeFor[In](), out: reflect.TypeFor[Out](), read: read, add: func(t tools, srv *mcp.Server, s *ToolSpec) {
		ann := s.Annotations
		tool := &mcp.Tool{Name: s.Name, Title: s.Title, Description: s.Description, Annotations: &ann}
		if s.App && !t.noApps {
			tool.Meta = toolAppMeta()
		}
		mcp.AddTool(srv, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			res, out, err := h(t, ctx, req, in)
			if err == nil && res == nil && s.Untrusted != nil {
				cleanUntrusted(&out, s.Untrusted)
				res, err = untrustedResult(out, s.Untrusted)
			}
			noteCall(ctx, out, err)
			return res, out, err
		})
	}}
}

var (
	closed = false
	// readOnly are the annotations of every read tool: no side effects, closed world (only this adnek instance).
	readOnly = mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closed}
	open     = true
	// createOnly are write tools that only add (annotations, sites, proposals); overwrites may change existing objects.
	createOnly = mcp.ToolAnnotations{DestructiveHint: &closed, OpenWorldHint: &closed}
	overwrites = mcp.ToolAnnotations{DestructiveHint: &open, OpenWorldHint: &closed}
	// replaces sets a whole value (the same call twice changes nothing more); deletes removes an object.
	replaces = mcp.ToolAnnotations{DestructiveHint: &open, IdempotentHint: true, OpenWorldHint: &closed}
	deletes  = replaces
	// sendsOut configures or sends messages to destinations outside adnek (email, Slack, Teams, webhooks): open world.
	sendsOut = mcp.ToolAnnotations{DestructiveHint: &open, OpenWorldHint: &open}
	// proposes files changes, run only once a person approves them; they may send out (alerts, reports, webhooks).
	proposes = mcp.ToolAnnotations{DestructiveHint: &closed, OpenWorldHint: &open}
)

const (
	listSitesDescription  = "List the websites and apps (sites) of your organization, and its groups, with id (site_id), name, domain (an app id for apps), timezone, currency (ISO 4217 of revenue values), first_event_at/last_event_at (null = no data received yet; query only within that range), kind (website, app or group; a group reports on the websites and apps in site_ids) and features (the report areas that are on, e.g. ecommerce, funnels, internal_search; data of off features is still collected and queryable). Use the id in query's site_ids and the timezone as query's timezone."
	getCatalogDescription = "List all metrics (what can be measured, with unit and whether higher is better) and dimensions (what results can be grouped or filtered by) with their exact definitions, including the organization's calculated metrics (ids calc:<id>). Call this before query to pick valid ids."
)

// visitTrusted are the strings of a visit that adnek derives (ids, channel, geo and device families, goal names);
// visitColumns are the ones visitors send.
func visitTrusted(more ...string) []string {
	return append([]string{"id", "visitor_id", "channel", "country", "region", "city", "device_type", "os", "browser", "goals"}, more...)
}

// registry lists every tool, in registration order. Text written by org members (names, notes, definitions) is
// Untrusted where a tool marked it before the registry, else Trusted.
var registry = []*ToolSpec{
	{Name: "list_sites", Title: "List sites", Description: listSitesDescription, Perm: authz.SitesRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly,
		Trusted: []string{"sites"}, bind: bind(tools.listSites)},
	{Name: "get_catalog", Title: "Get metric and dimension catalog", Description: getCatalogDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"metrics", "dimensions"}, bind: bind(tools.getCatalog)},
	{Name: "query", Title: "Query analytics", Description: queryDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly, EmbedOK: true, App: true,
		// Rows are untyped ([][]any): the handler marks every string column of the query itself.
		Trusted: []string{"columns", "rows", "totals", "comparison", "next_cursor"}, bind: bind(tools.query)},
	{Name: "get_realtime", Title: "Get realtime activity", Description: realtimeDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"top_pages", "top_channels", "top_countries"},
		Offered:   func(o Options) bool { return o.Realtime != nil }, bind: bind(tools.getRealtime)},
	{Name: "get_transitions", Title: "Get page transitions", Description: transitionsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"page", "previous", "next"},
		Offered:   func(o Options) bool { return o.Transitions != nil }, bind: bind(tools.getTransitions)},
	{Name: "get_exception", Title: "Get an error group", Description: exceptionDescription, Perm: authz.StatsRead,
		Class: ClassErrorText, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"type", "message", "stack", "app_version", "release", "env", "route", "first_release",
			"last_release", "resolved_in_release"},
		Trusted: []string{"fingerprint", "source", "state", "note"},
		Offered: func(o Options) bool { return o.Exception != nil }, bind: bind(tools.getException)},
	{Name: "list_error_groups", Title: "List error groups", Description: errorGroupsDescription, Perm: authz.StatsRead,
		Class: ClassErrorText, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"type", "message", "first_release", "last_release", "resolved_in_release"},
		Trusted:   []string{"fingerprint", "source", "state", "note"},
		Offered:   func(o Options) bool { return o.ErrorGroups != nil }, bind: bind(tools.listErrorGroups)},
	{Name: "set_error_group_state", Title: "Set an error group's state", Description: errorStateDescription,
		Perm: api.ErrorStatePermission, Class: ClassErrorText, Toolset: ToolsetAgent,
		Annotations: mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: &closed, OpenWorldHint: &closed}, // T0 (concept §6.7)
		Trusted:     writeResultTrusted, Untrusted: writeResultUntrusted, Redact: []string{"note"},
		Offered: func(o Options) bool { return writable(o) && o.Exception != nil }, bind: bindWrite(planErrorState)},
	{Name: "list_goals", Title: "List goals", Description: goalsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"goals"}, Offered: func(o Options) bool { return o.Goals != nil }, bind: bind(tools.listGoals)},
	{Name: "list_custom_dimensions", Title: "List custom dimensions", Description: customDimensionsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"dimensions"}, Offered: func(o Options) bool { return o.Dimensions != nil }, bind: bind(tools.listCustomDimensions)},
	{Name: "list_event_props", Title: "List custom property keys", Description: eventPropsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"key"}, Offered: func(o Options) bool { return o.PropKeys != nil }, bind: bind(tools.listEventProps)},
	{Name: "list_funnels", Title: "List funnels", Description: listFunnelsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"funnels"}, Offered: func(o Options) bool { return o.Funnels != nil }, bind: bind(tools.listFunnels)},
	{Name: "run_funnel", Title: "Run a funnel", Description: runFunnelDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"breakdown"}, Trusted: []string{"unit", "from", "to", "steps", "previous"},
		Offered: func(o Options) bool { return o.Funnels != nil && o.RunFunnel != nil }, bind: bind(tools.runFunnel)},
	{Name: "list_segments", Title: "List segments", Description: segmentsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"segments"}, Offered: func(o Options) bool { return o.Segments != nil }, bind: bind(tools.listSegments)},
	{Name: "get_insights", Title: "Find movers and shakers", Description: insightsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly,
		Untrusted: []string{"value"}, Trusted: []string{"metric", "from", "to", "compare_from", "compare_to", "dimensions.dimension"},
		bind: bind(tools.getInsights)},
	{Name: "list_reports", Title: "List saved reports", Description: reportsToolDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"name", "description"}, Trusted: []string{"reports.definition", "reports.visibility"},
		Offered: func(o Options) bool { return o.Explore != nil }, bind: bind(tools.listReports)},
	{Name: "run_saved_report", Title: "Run a saved report", Description: runSavedReportDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly, Phase: "P2",
		// Rows are untyped: query marks every string column itself.
		Trusted: []string{"columns", "rows", "totals", "comparison", "next_cursor"},
		Offered: func(o Options) bool { return o.Explore != nil }, bind: bind(tools.runSavedReport)},
	{Name: "list_annotations", Title: "List annotations", Description: annotationsToolDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"note", "author"}, Trusted: []string{"day", "end_day", "visibility"},
		Offered: func(o Options) bool { return o.Explore != nil }, bind: bind(tools.listAnnotations)},
	{Name: "create_annotation", Title: "Annotate a day", Description: createAnnotationDescription, Perm: authz.AnnotationsWrite,
		Class: ClassAggregate, Toolset: ToolsetAgent, Tier: T0, Annotations: createOnly,
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, Redact: []string{"note"}, // the caller's own note
		Offered: writable, bind: bindWrite(planAnnotation)},
	{Name: "get_own_website_traffic", Title: "Traffic between own websites", Description: ownWebsiteTrafficDescription,
		Perm: authz.StatsRead, Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"name"}, Trusted: []string{"nodes.domain"}, bind: bind(tools.getOwnWebsiteTraffic)},
	{Name: "get_journeys", Title: "Journeys across a group", Description: journeysDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Offered: func(o Options) bool { return o.Journeys != nil }, bind: bind(tools.getJourneys)},
	{Name: "get_retention", Title: "Retention cohorts", Description: retentionDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Trusted: []string{"granularity", "by", "from", "to", "cohorts.period"},
		Offered: func(o Options) bool { return o.Retention != nil }, bind: bind(tools.getRetention)},
	{Name: "get_heatmap", Title: "Heatmap of a page", Description: heatmapDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"url", "pages", "elements"}, Trusted: []string{"device"},
		Offered: func(o Options) bool { return o.Heatmap != nil }, bind: bind(tools.getHeatmap)},
	{Name: "get_attribution", Title: "Conversion attribution across visits", Description: attributionDescription,
		Perm: authz.StatsRead, Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"rows.value"}, Trusted: []string{"model", "dimension"},
		Offered: func(o Options) bool { return o.Attribution != nil }, bind: bind(tools.getAttribution)},
	{Name: "get_paths", Title: "Page paths (user flow)", Description: pathsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"page", "steps"}, Trusted: []string{"mode"},
		Offered: func(o Options) bool { return o.Paths != nil }, bind: bind(tools.getPaths)},
	{Name: "get_experiments", Title: "A/B experiments", Description: experimentsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"experiments"},
		Offered:   func(o Options) bool { return o.Experiments != nil }, bind: bind(tools.getExperiments)},
	{Name: "get_bots", Title: "Bots and crawlers", Description: botsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"top_bots.bot", "top_pages.path"},
		Trusted:   []string{"categories.name", "sources.name", "top_bots.category", "top_bots.last_seen", "trend"},
		Offered:   func(o Options) bool { return o.Bots != nil }, bind: bind(tools.getBots)},
	{Name: "get_ai_traffic", Title: "AI traffic", Description: aiTrafficDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"sources.name", "pages.path"}, Trusted: []string{"trend"},
		Offered: func(o Options) bool { return o.AITraffic != nil }, bind: bind(tools.getAITraffic)},
	{Name: "get_forms", Title: "Form analytics", Description: formsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"form", "page", "field"},
		Offered:   func(o Options) bool { return o.Forms != nil }, bind: bind(tools.getForms)},
	{Name: "get_media", Title: "Media analytics", Description: mediaDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"media", "title", "kind"},
		Offered:   func(o Options) bool { return o.Media != nil }, bind: bind(tools.getMedia)},
	{Name: "list_recordings", Title: "List session recordings", Description: recordingsDescription, Perm: authz.VisitsRead,
		Class: ClassVisitor, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: append([]string{"recordings.paths"}, visitColumns("recordings.visit.")...), Trusted: visitTrusted("next_cursor"),
		Offered: func(o Options) bool { return o.Recordings != nil }, bind: bind(tools.listRecordings)},
	{Name: "list_visits", Title: "Visits log", Description: visitsDescription, Perm: authz.VisitsRead,
		Class: ClassVisitor, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: visitColumns("visits."), Trusted: visitTrusted("next_cursor"),
		Offered: func(o Options) bool { return o.Visits != nil }, bind: bind(tools.listVisits)},
	{Name: "get_visit", Title: "One visit with its actions", Description: visitDescription, Perm: authz.VisitsRead,
		Class: ClassVisitor, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: append(visitColumns(""), "action_list.path", "action_list.title", "action_list.name", "action_list.search"),
		Trusted:   visitTrusted("action_list.type", "recording_ids"),
		Offered:   func(o Options) bool { return o.Visits != nil }, bind: bind(tools.getVisit)},
	{Name: "get_visitor_profile", Title: "Visitor or user profile", Description: profileDescription, Perm: authz.VisitsRead,
		Class: ClassVisitor, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: append(visitColumns("visitor.visits."), visitColumns("user.visits.")...),
		Trusted:   visitTrusted("user_id", "devices", "locations", "note"),
		Offered:   func(o Options) bool { return o.Visits != nil }, bind: bind(tools.getVisitorProfile)},
	{Name: "list_dashboards", Title: "List dashboards", Description: dashboardsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetConfig, Annotations: readOnly,
		Untrusted: []string{"name", "widgets.title", "widgets.text"},
		Trusted: []string{"widgets.id", "widgets.type", "widgets.metrics", "widgets.dimension", "widgets.interval",
			"widgets.geo", "visibility"},
		Offered: func(o Options) bool { return o.Dashboards != nil }, bind: bind(tools.listDashboards)},
	{Name: "list_alerts", Title: "List alerts", Description: alertsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetConfig, Annotations: readOnly,
		Untrusted: []string{"name", "filter"}, Trusted: []string{"metric", "period", "condition", "state"},
		Offered: func(o Options) bool { return o.Notify != nil }, bind: bind(tools.listAlerts)},
	{Name: "list_scheduled_reports", Title: "List scheduled reports", Description: scheduledDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetConfig, Annotations: readOnly,
		Untrusted: []string{"name", "sections.title"},
		Trusted:   []string{"sections.kind", "sections.metrics", "sections.dimension", "period", "timezone"},
		Offered:   func(o Options) bool { return o.Notify != nil }, bind: bind(tools.listScheduledReports)},
	{Name: "list_orders", Title: "List ecommerce orders", Description: ordersDescription, Perm: authz.StatsRead,
		Class: ClassCommerce, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"orders.order_id", "orders.items.sku", "orders.items.name", "orders.items.category"},
		Trusted:   []string{"currency", "original_currency"}, // ISO 4217, checked by the collector
		Offered:   func(o Options) bool { return o.Orders != nil }, bind: bind(tools.listOrders)},
	{Name: "get_subscriptions", Title: "Subscriptions report", Description: subscriptionsDescription, Perm: authz.StatsRead,
		Class: ClassCommerce, Toolset: ToolsetReporting, Annotations: readOnly,
		Untrusted: []string{"plans.plan"}, Trusted: []string{"currency", "totals.plan"}, // empty in totals
		Offered: func(o Options) bool { return o.Subscriptions != nil }, bind: bind(tools.getSubscriptions)},
	{Name: "get_timeseries", Title: "Time series with comparison", Description: timeseriesDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly, EmbedOK: true,
		Trusted: []string{"interval", "from", "to", "compare_from", "compare_to", "points", "totals", "previous_totals", "note"},
		bind:    bind(tools.getTimeseries)},
	{Name: "get_anomalies", Title: "Find unusual days", Description: anomaliesDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly, EmbedOK: true,
		Trusted: []string{"from", "to", "anomalies"}, bind: bind(tools.getAnomalies)},
	{Name: "get_forecast", Title: "Forecast a metric", Description: forecastDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly,
		Trusted: []string{"metric", "history_from", "history_to", "model", "weekday_effect", "points.date"},
		bind:    bind(tools.getForecast)},
	{Name: "explain_change", Title: "Explain a change", Description: explainDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly,
		Untrusted: []string{"drivers.value", "offsetting.value", "dimensions.top_value", "annotations.note", "annotations.author"},
		Trusted: []string{"metric", "from", "to", "compare_from", "compare_to", "direction", "drivers.dimension",
			"offsetting.dimension", "dimensions.dimension", "annotations.day", "annotations.end_day",
			"annotations.visibility"},
		bind: bind(tools.explainChange)},
	{Name: "suggest_goals", Title: "Suggest goals", Description: suggestGoalsDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly,
		Untrusted: []string{"suggestions.value", "suggestions.goal.name", "suggestions.goal.match_value"},
		Trusted: []string{"from", "to", "suggestions.source", "suggestions.reason", "suggestions.goal.match_type",
			"suggestions.goal.conditions", "suggestions.goal.value_mode"},
		bind: bind(tools.suggestGoals)},
	// P1 state, digest and tracking integration (state.go, digest.go, install.go): codes, counts and settings only.
	{Name: "get_access", Title: "Your access", Description: getAccessDescription, Perm: authz.OrgRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly, Phase: "P1",
		Trusted: []string{"principal", "credential", "role", "scopes", "org_permissions", "sites", "policy", "tools",
			"step_up_tools", "tiers", "restrictions", "limits.calls.limit"},
		bind: bind(tools.getAccess)},
	{Name: "get_org_state", Title: "Organization overview", Description: getOrgStateDescription, Perm: authz.OrgRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly, Phase: "P1",
		Trusted: []string{"policy", "members_by_role", "mcp_calls", "sites"}, bind: bind(tools.getOrgState)},
	{Name: "get_site_state", Title: "Site overview", Description: getSiteStateDescription, Perm: authz.SitesRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly, Phase: "P1",
		Untrusted: []string{"config", "publishable_keys.name"}, // written by organization members
		Trusted: []string{"site", "privacy", "health", "publishable_keys.last4", "publishable_keys.allowed_origins", "site_url",
			"settings_urls"},
		bind: bind(tools.getSiteState)},
	{Name: "get_digest", Title: "What changed", Description: getDigestDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetInsights, Annotations: readOnly, Phase: "P1",
		Trusted: []string{"since", "sites"}, bind: bind(tools.getDigest)},
	{Name: "get_tracking_setup", Title: "Tracking setup", Description: getTrackingSetupDescription, Perm: authz.SitesRead,
		Class: ClassAggregate, Toolset: ToolsetTracking, Annotations: readOnly, Phase: "P1",
		Untrusted: []string{"publishable_keys.name"},
		Trusted: []string{"kind", "platform", "endpoint", "snippet", "steps", "consent_mode", "consent", "publishable_keys.last4",
			"publishable_keys.allowed_origins", "key_note", "verify", "settings_url", "tracking_host_note"},
		Offered: func(o Options) bool { return o.State != nil }, bind: bind(tools.getTrackingSetup)},
	{Name: "verify_install", Title: "Verify a tracking install", Description: verifyInstallDescription, Perm: authz.SitesRead,
		Class: ClassAggregate, Toolset: ToolsetTracking, Annotations: readOnly, Phase: "P1",
		// expected.name echoes the caller's own names; codes are checked against fixed lists or a version pattern.
		Trusted: []string{"counted_from", "expected", "platforms", "app_versions", "sdk_versions", "drops_last_hour", "hints"},
		bind:    bind(tools.verifyInstall)},
	// P2 writes (writes.go, writetools.go): each through the dispatch adapter and the tier machinery.
	{Name: "save_segment", Title: "Save a segment", Description: saveSegmentDescription, Perm: authz.SegmentsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2", // private T0, shared T1
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, Redact: []string{"description"},
		Offered: writable, bind: bindWrite(planSegment)},
	{Name: "save_goal", Title: "Save a goal", Description: saveGoalDescription, Perm: authz.GoalsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planGoal)},
	{Name: "delete_goal", Title: "Delete a goal", Description: deleteGoalDescription, Perm: authz.GoalsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Phase: "P2",
		Annotations: deletes, Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteGoal)},
	{Name: "create_site", Title: "Add a website or app", Description: createSiteDescription, Perm: authz.SitesCreate,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: createOnly, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planSite)},
	{Name: "delete_segment", Title: "Delete a segment", Description: deleteSegmentDescription, Perm: authz.SegmentsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteSegment)},
	{Name: "save_dashboard", Title: "Save a dashboard", Description: saveDashboardDescription, Perm: authz.DashboardsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDashboard)},
	{Name: "delete_dashboard", Title: "Delete a dashboard", Description: deleteDashboardDescription, Perm: authz.DashboardsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteDashboard)},
	{Name: "save_report", Title: "Save an Explorer report", Description: saveReportDescription, Perm: authz.DashboardsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, Redact: []string{"description"},
		Offered: writable, bind: bindWrite(planReport)},
	{Name: "delete_report", Title: "Delete a saved report", Description: deleteReportDescription, Perm: authz.DashboardsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteReport)},
	{Name: "save_funnel", Title: "Save a funnel", Description: saveFunnelDescription, Perm: authz.FunnelsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planFunnel)},
	{Name: "delete_funnel", Title: "Delete a funnel", Description: deleteFunnelDescription, Perm: authz.FunnelsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteFunnel)},
	{Name: "save_calculated_metric", Title: "Save a calculated metric", Description: saveCalcDescription, Perm: authz.GoalsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planCalc)},
	{Name: "delete_calculated_metric", Title: "Delete a calculated metric", Description: deleteCalcDescription, Perm: authz.GoalsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteCalc)},
	{Name: "save_custom_dimension", Title: "Save a custom dimension", Description: saveDimensionDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: overwrites, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, Redact: []string{"description"},
		Offered: writable, bind: bindWrite(planDimension)},
	{Name: "set_site_search", Title: "Set site search parameters", Description: setSiteSearchDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: replaces, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planSiteSearch)},
	{Name: "update_site", Title: "Change a website or app", Description: updateSiteDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: replaces, Phase: "P2", // T2 when it changes data collection
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planUpdateSite)},
	{Name: "create_publishable_key", Title: "Create a publishable key", Description: createKeyDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: createOnly, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planCreateKey)},
	{Name: "revoke_publishable_key", Title: "Revoke a publishable key", Description: revokeKeyDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T2, Annotations: deletes, Phase: "P2",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planRevokeKey)},
	// One plan of the changes above: any of their permissions makes it usable (anyOf, set in init), each change still
	// needs its own (planConfig); the tier is the highest of the plan.
	{Name: "apply_config_plan", Title: "Apply a configuration plan", Description: applyPlanDescription, Perm: authz.GoalsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T1, Annotations: sendsOut, Phase: "P2", // its steps may be alerts, reports, webhooks
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planConfig)},
	// P3 data collection (privacytools.go): privacy tighten T1 / shorten retention T2 / loosen refused, tracking
	// configuration T2, ingest tokens T2 (the secret only on adnek's approval page), delete_site T2 to the trash.
	{Name: "update_privacy", Title: "Tighten privacy settings", Description: updatePrivacyDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T1, Annotations: replaces, Phase: "P3", // T2 when it shortens the retention
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planPrivacy)},
	{Name: "update_tracking_config", Title: "Change data collection", Description: updateTrackingDescription, Perm: authz.SitesManage,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T2, Annotations: replaces, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planTracking)},
	{Name: "request_ingest_token", Title: "Ask for a server-side tracking token", Description: requestIngestTokenDescription,
		Perm: authz.SitesManage, Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T2, Annotations: createOnly, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, single: true,
		Offered: writable, bind: bindWrite(planIngestToken)},
	{Name: "delete_site", Title: "Delete a website or app (to the trash)", Description: deleteSiteDescription, Perm: authz.SitesDelete,
		Class: ClassAggregate, Toolset: ToolsetTracking, Tier: T2, Annotations: deletes, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteSite)},
	// P3 outbound (outbound.go): everything that can send data out is T2 and goes to existing, verified destinations only.
	{Name: "list_notification_targets", Title: "Verified notification destinations", Description: listTargetsDescription,
		Perm: authz.AlertsWrite, Class: ClassAggregate, Toolset: ToolsetConfig, Annotations: readOnly, Phase: "P3",
		Untrusted: []string{"members.name", "channels.name"}, Trusted: []string{"members.email", "channels.kind", "settings_url"},
		Offered: writable, bind: bind(tools.listNotificationTargets)},
	{Name: "save_alert", Title: "Save an alert", Description: saveAlertDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: sendsOut, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planAlert)},
	{Name: "delete_alert", Title: "Delete an alert", Description: deleteAlertDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: deletes, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteAlert)},
	{Name: "save_scheduled_report", Title: "Save a scheduled report", Description: saveReportsDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: sendsOut, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planScheduledReport)},
	{Name: "delete_scheduled_report", Title: "Delete a scheduled report", Description: deleteScheduledDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: deletes, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteScheduledReport)},
	{Name: "save_webhook", Title: "Save an event webhook", Description: saveWebhookDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: sendsOut, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planWebhook)},
	{Name: "delete_webhook", Title: "Delete an event webhook", Description: deleteWebhookDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: deletes, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planDeleteWebhook)},
	{Name: "send_test_notification", Title: "Send a test notification", Description: sendTestDescription, Perm: authz.AlertsWrite,
		Class: ClassAggregate, Toolset: ToolsetConfig, Tier: T2, Annotations: sendsOut, Phase: "P3",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted,
		Offered: writable, bind: bindWrite(planSendTest)},
	// P4 (invite.go): the one IAM write, always an approval; adnek invites as the approver and sends the email.
	{Name: "invite_member", Title: "Ask to invite a member", Description: inviteMemberDescription, Perm: authz.MembersInvite,
		Class: ClassAggregate, Toolset: ToolsetState, Tier: T2, Annotations: sendsOut, Phase: "P4",
		Trusted: writeResultTrusted, Untrusted: writeResultUntrusted, single: true,
		Offered: func(o Options) bool { return writable(o) && o.InviteMail }, bind: bindWrite(planInvite)},
	{Name: "list_members", Title: "List members", Description: listMembersDescription, Perm: authz.MembersRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly, Phase: "P2",
		Untrusted: []string{"name"}, Trusted: []string{"email", "role", "sites.role"},
		Offered: func(o Options) bool { return o.State != nil }, bind: bind(tools.listMembers)},
	{Name: "list_audit_events", Title: "Audit log", Description: listAuditDescription, Perm: authz.AuditRead,
		Class: ClassAggregate, Toolset: ToolsetState, Annotations: readOnly, Phase: "P2",
		Untrusted: []string{"actor.name", "actor.oauth_client_id", "target_id", "details"}, // written by members and clients
		Trusted:   []string{"action", "outcome", "actor.type", "actor.credential_type", "target_type", "request_id", "next_cursor"},
		Offered:   writable, bind: bind(tools.listAuditEvents)},
	{Name: "propose", Title: "Propose to the owner", Description: proposeDescription, Perm: authz.OrgRead,
		Class: ClassAggregate, Toolset: ToolsetAgent, Tier: T0, Annotations: proposes, Phase: "P2",
		Trusted:   []string{"status", "approval_id", "approval_url", "changes.action", "changes.object"},
		Untrusted: []string{"changes.label", "changes.fields"}, Redact: []string{"rationale", "evidence"},
		Offered: writable, bind: bind(tools.propose)},
	{Name: "get_approval", Title: "Status of an approval", Description: getApprovalDescription, Perm: authz.OrgRead,
		Class: ClassAggregate, Toolset: ToolsetAgent, Annotations: readOnly, Phase: "P2",
		Trusted:   []string{"id", "kind", "status", "approval_url", "changes.action", "changes.object", "items.tool", "items.status"},
		Untrusted: []string{"title", "changes.label", "changes.fields", "items.result", "items.error", "error"},
		Offered:   writable, bind: bind(tools.getApproval)},
	// P4 output (charts.go, exports.go, uiapp.go): charts drawn by adnek, files returned to the caller.
	{Name: "render_chart", Title: "Draw a chart", Description: renderChartDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly, EmbedOK: true, App: true, Phase: "P4",
		// data.rows are untyped: the handler marks every string column of the query itself, as query does.
		Trusted: []string{"type", "theme", "format", "data"}, bind: bind(tools.renderChart)},
	{Name: "export_report", Title: "Export a report file", Description: exportReportDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly, Phase: "P4",
		Trusted: []string{"report_id", "status", "format", "file", "error"}, bind: bind(tools.exportReport)},
	{Name: "get_export", Title: "Fetch an exported file", Description: getExportDescription, Perm: authz.StatsRead,
		Class: ClassAggregate, Toolset: ToolsetReporting, Annotations: readOnly, Phase: "P4",
		Trusted: []string{"report_id", "status", "format", "file", "error"}, bind: bind(tools.getExport)},
}

// specs indexes registry by tool name (filled in init: propose looks tools up in it).
var specs map[string]*ToolSpec

func init() {
	m := make(map[string]*ToolSpec, len(registry))
	for _, s := range registry {
		if s.Phase == "" {
			s.Phase = "P0" // the tools that existed before the MCP concept
		}
		m[s.Name] = s
	}
	specs = m
	plan := m["apply_config_plan"] // usable with the permission of any change it may make
	for _, s := range registry {
		if planTool(s) && !slices.Contains(plan.anyOf, s.Perm) {
			plan.anyOf = append(plan.anyOf, s.Perm)
		}
	}
}

// addTools registers every tool the options support.
func (t tools) addTools(srv *mcp.Server) {
	for _, s := range registry {
		if s.Offered == nil || s.Offered(t.o) {
			s.bind.add(t, srv, s)
		}
	}
}
