// Package semantic is the single source of truth for metrics and dimensions.
// It validates semantic queries against the catalog and compiles them to
// parameterised ClickHouse SQL. REST, MCP and the UI all go through it.
package semantic

import (
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Metric units.
const (
	UnitCount   = "count"
	UnitRatio   = "ratio"
	UnitPercent = "percent"
	UnitSeconds = "seconds"
	// UnitCurrency values are amounts in the queried sites' currency (sites.Site.Currency, ecommerce.go).
	UnitCurrency = "currency"
)

// Good directions: which way a change of the metric is an improvement.
const (
	GoodUp      = "up"
	GoodDown    = "down"
	GoodNeutral = "neutral"
)

// Metric is an aggregate that can be queried.
type Metric struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description" doc:"Short plain-language definition (max 120 characters)."`
	Details       string `json:"details" doc:"Full definition: how the metric is computed and its caveats."`
	Unit          string `json:"unit" enum:"count,ratio,percent,seconds,milliseconds,currency" doc:"currency: an amount in the site currency (see list_sites)."`
	GoodDirection string `json:"good_direction" enum:"up,down,neutral" doc:"Which direction of change is an improvement."`
	Class         string `json:"class" enum:"aggregate,visitor,commerce,error_text" doc:"Data class (scope.go): commerce = orders, revenue, refunds; an MCP client whose organization or credential denies the class cannot query it."`

	expr        string    // event mode: trusted aggregate over event rows; "" = session-only metric
	pageExpr    string    // event mode under page-scoped dimensions/filters; "" = expr
	sessionExpr string    // session mode: trusted aggregate over the session rows of sessionInner
	goal        *goalSpec // goal metric: expressions are built per query from the org's goals (goals.go)
	itemExpr    string    // items mode: trusted aggregate over ecommerce_items rows; "" = not an item metric (ecommerce.go)
	exit        bool      // exits / exit_rate: event mode only, built per query (exitSQL, query.go)
	calc        *calcSpec // calculated metric: two resolved operands combined per query (calcmetrics.go)
	activeExpr  string    // active-user metric: aggregate over the daily rows a1, a7, a30 of compileActive (active.go)
}

// session reports whether the metric is only defined per visit and forces session mode.
func (m Metric) session() bool { return m.expr == "" && m.goal == nil && m.sessionExpr != "" }

// Dimension is an attribute results can be grouped and filtered by.
type Dimension struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description" doc:"Short plain-language definition (max 120 characters)."`
	Details     string   `json:"details" doc:"Full definition and caveats."`
	Type        string   `json:"type"`
	Sensitivity string   `json:"sensitivity" enum:"aggregate,visitor" doc:"visitor: identifies single visitors or visits; usable only with visits:read (scope.go)."`
	Class       string   `json:"class" enum:"aggregate,visitor,commerce,error_text" doc:"Data class (scope.go): visitor = identifies visitors, commerce = products, error_text = text of reported errors; an MCP client whose organization or credential denies the class cannot query it."`
	Values      []string `json:"values,omitempty" doc:"The complete value set in its natural order (buckets, weekdays, hours); absent for open-ended dimensions."`

	visit   string // visit-level, computed in the outer session-mode query from the visit row (engagement.go); forces session mode
	history bool   // visit reads s_visitno: the visit's number among its visitor's visits (engagement.go)
	column  string // trusted SQL expression
	session bool   // constant within a visit (stamped from its first action by ingest, or site); else event-level
	page    bool   // page-scoped event-level dimension: visitors/visits count pageview rows only
	rows    string // trusted condition: grouping by it reads only these action rows (event_name: no pageviews)
	agg     string // visit-level, computed per visit from its actions (trusted aggregate); forces session mode
	item    bool   // product dimension: a column of ecommerce_items; forces items mode (ecommerce.go)
}

// propsPrefix marks dynamic custom-property dimensions ("props.plan").
const propsPrefix = "props."

// Catalog holds the known metrics and dimensions.
type Catalog struct {
	metrics    []Metric
	dimensions []Dimension
	metricByID map[string]Metric
	dimByID    map[string]Dimension

	raw      bool          // never read the visits table (RawOnly)
	visitGap time.Duration // longest gap between two actions of one visit (WithSessionTimeout)

	// Site network (network.go, withNetwork): trusted expressions of the org site of the referrer and of an outlink
	// target; netInternal resolves the internal network dimensions.
	netReferrer, netOutlink string
	netInternal             bool

	channelRules []sites.ChannelRule // custom_channel rules of the queried org (channels.go, withChannelRules)
}

// RawOnly returns a copy of c that compiles every query against raw events, never the visits table.
// For equivalence tests and for comparing a suspicious result.
func (c *Catalog) RawOnly() *Catalog {
	cp := *c
	cp.raw = true
	return &cp
}

// WithSessionTimeout returns a copy of c for visits that end after d of inactivity (ADNEK_SESSION_TIMEOUT).
// The sessions table keeps one row per visit and UTC day; a visit continues across midnight only if its
// last action before midnight is within d of it, so only rows that close to midnight are stitched per query.
// A timeout lowered after data was written needs the old, longer value here until that data has aged out.
func (c *Catalog) WithSessionTimeout(d time.Duration) *Catalog {
	cp := *c
	cp.visitGap = d
	return &cp
}

// sessionInner aggregates the events of one visit into one row; sessionExpr of every metric reads its aliases.
// %[1]s is "" or " AND (<match>)": under positive event-level filters the action counters count matching
// actions only (as event mode does), while s_actions and s_dur always cover the whole visit.
// Selected session-level dimensions are appended as any(<column>) AS d<i>.
// This raw path rebuilds visits per query (GROUP BY session_id over the whole range); queries without
// event-level filters or goals read the visits table instead (sessionRow, sessionMerge).
// Product views are no action of their own (they annotate a page); the ecommerce counters s_ord, s_cart and s_rev
// always cover the whole visit.
// The app counters s_inst, s_upd, s_exc and s_crash follow the match like s_pv; s_crashed (the visit crashed, for the
// crash-free shares) always covers the whole visit (apps.go).
const sessionInner = "SELECT session_id, any(visitor_id) AS s_visitor, min(ts) AS s_start, countIf(type NOT IN " + passiveTypes + ") AS s_actions," +
	" countIf(type = 'pageview'%[1]s) AS s_pv, countIf(type = 'event'%[1]s) AS s_ev, countIf(type = 'outlink'%[1]s) AS s_ol," +
	" countIf(type = 'download'%[1]s) AS s_dl, (toUnixTimestamp64Milli(max(ts)) - toUnixTimestamp64Milli(min(ts))) / 1000 AS s_dur," +
	" countIf(type = 'order') AS s_ord, countIf(type = 'cart_update') AS s_cart, sumIf(revenue, type IN ('order', 'refund')) AS s_rev" +
	", countIf(type = 'app_install'%[1]s) AS s_inst, countIf(type = 'app_update'%[1]s) AS s_upd, countIf(" + exceptionRows + "%[1]s) AS s_exc," +
	" countIf(" + crashRows + "%[1]s) AS s_crash, countIf(" + crashRows + ") AS s_crashed"

// sessionRow and sessionMerge produce the same columns as sessionInner from the visits table (ClickHouse
// migration 00004): one row per visit and UTC day, filled by a materialized view. sessionRow reads a visit
// that lies within one UTC day (read with FINAL), sessionMerge stitches the day rows of a visit across midnight
// (GROUP BY session_id). Selected session-level dimensions are appended as <column> or any(<column>) AS d<i>.
const (
	sessionRow = "SELECT session_id, visitor_id AS s_visitor, start AS s_start, actions AS s_actions, pageviews AS s_pv," +
		" events AS s_ev, outlinks AS s_ol, downloads AS s_dl, (toUnixTimestamp64Milli(end) - toUnixTimestamp64Milli(start)) / 1000 AS s_dur," +
		" orders AS s_ord, carts AS s_cart, revenue AS s_rev" +
		", installs AS s_inst, updates AS s_upd, exceptions AS s_exc, crashes AS s_crash, crashes AS s_crashed"
	sessionMerge = "SELECT session_id, any(visitor_id) AS s_visitor, min(start) AS s_start, sum(actions) AS s_actions, sum(pageviews) AS s_pv," +
		" sum(events) AS s_ev, sum(outlinks) AS s_ol, sum(downloads) AS s_dl," +
		" (toUnixTimestamp64Milli(max(end)) - toUnixTimestamp64Milli(min(start))) / 1000 AS s_dur," +
		" sum(orders) AS s_ord, sum(carts) AS s_cart, sum(revenue) AS s_rev" +
		", sum(installs) AS s_inst, sum(updates) AS s_upd, sum(exceptions) AS s_exc, sum(crashes) AS s_crash, sum(crashes) AS s_crashed"
)

// periodNote is the period rule of the count metrics: one number alone, next to visit-level metrics and as a totals
// row (perVisit, query.go).
const periodNote = ". A visit belongs, with all its actions, to the period it starts in; breakdowns by page, URL, title, host, " +
	"event name or custom property count the actions inside the period instead."

// DefaultCatalog returns the built-in catalog for the events table.
func DefaultCatalog() *Catalog {
	metrics := []Metric{
		{
			ID: "visitors", Name: "Visitors", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Unique visitors in the period.",
			Details: "Distinct visitor ids of the visits starting in the period" + periodNote + " Cookieless visitor ids rotate daily, so over multi-day ranges a returning cookieless visitor counts once per day. " +
				"Under page, URL or title only visitors with a pageview of that page count, so per-page visitors never exceed pageviews; " +
				"under a filter on (or breakdown by) actions that are no pageviews, such as exceptions or custom events, the visitors of those " +
				"actions count. Errors that joined no visit are not counted here; exception_visitors counts them.",
			expr: "uniqIf(visitor_id, " + linked + ")", pageExpr: "uniqIf(visitor_id, type = 'pageview')", sessionExpr: "uniq(s_visitor)",
		},
		{
			ID: "visits", Name: "Visits", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Sessions: a series of actions by one visitor without a 30 minute gap.",
			Details: "Visits starting in the period" + periodNote + " A visit ends after 30 minutes of inactivity; a new campaign (utm_source or utm_campaign) also starts a new visit. " +
				"Under page, URL or title only visits with a pageview of that page count; under a filter on (or breakdown by) actions " +
				"that are no pageviews, such as exceptions or custom events, the visits with those actions.",
			// Session mode has exactly one row per visit, so count() is exact (and cheaper than uniq).
			expr: "uniqIf(session_id, " + linked + ")", pageExpr: "uniqIf(session_id, type = 'pageview')", sessionExpr: "count()",
		},
		{
			ID: "pageviews", Name: "Pageviews", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Number of page views.",
			Details:     "Every tracked page load or SPA navigation counts, including repeated views of the same page in one visit" + periodNote,
			expr:        "countIf(type = 'pageview')", sessionExpr: "sum(s_pv)",
		},
		{
			ID: "events", Name: "Events", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Number of custom events.",
			Details:     "Actions sent with type=event (for example a signup or a button click). Outlinks and downloads are counted separately.",
			expr:        "countIf(type = 'event')", sessionExpr: "sum(s_ev)",
		},
		{
			ID: "outlinks", Name: "Outlinks", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Clicks on links to other websites.",
			Details:     "Clicks on links whose host differs from the tracked site. The target URL is the event name.",
			expr:        "countIf(type = 'outlink')", sessionExpr: "sum(s_ol)",
		},
		{
			ID: "downloads", Name: "Downloads", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Clicks on file download links.",
			Details:     "Clicks on links to files such as PDFs or archives. The file URL is the event name.",
			expr:        "countIf(type = 'download')", sessionExpr: "sum(s_dl)",
		},
		{
			ID: "views_per_visit", Name: "Views per visit", Unit: UnitRatio, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Average pageviews per visit.",
			Details:     "Pageviews divided by visits, rounded to 2 decimals.",
			expr:        "round(countIf(type = 'pageview') / greatest(uniqIf(session_id, " + linked + "), 1), 2)",
			pageExpr:    "round(countIf(type = 'pageview') / greatest(uniqIf(session_id, type = 'pageview'), 1), 2)",
			sessionExpr: "round(sum(s_pv) / greatest(count(), 1), 2)",
		},
		{
			ID: "bounce_rate", Name: "Bounce rate", Unit: UnitPercent, GoodDirection: GoodDown, Class: ClassAggregate,
			Description: "Share of visits with only one action.",
			Details: "Percent of visits that consist of exactly one action (pageview, event, outlink or download), rounded to 1 decimal. " +
				"Visit-level metric: it cannot be broken down by page, URL, title, host, event name or custom properties.",
			sessionExpr: "round(100 * countIf(s_actions = 1) / count(), 1)",
		},
		{
			ID: "avg_visit_duration", Name: "Avg. visit duration", Unit: UnitSeconds, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Average time between the first and last action of a visit.",
			Details: "Mean of (last action time - first action time) per visit, in whole seconds. One-action visits count as 0 seconds. " +
				"Visit-level metric: it cannot be broken down by page, URL, title, host, event name or custom properties.",
			// Integer milliseconds: exact in any summation order, so the daily rollup (rollup.go) matches to the bit.
			sessionExpr: "round(sum(round(s_dur * 1000)) / count() / 1000)",
		},
		{
			ID: "exits", Name: "Exits", Unit: UnitCount, GoodDirection: GoodNeutral, Class: ClassAggregate,
			Description: "Visits that ended on the page: its pageview was the last of the visit.",
			Details: "Visits whose last pageview falls in the row, e.g. per page the visits that left the site from it (Matomo's exits). " +
				"Grouped by a dimension with exits as the first metric, rows without exits are left out: an exit pages report is " +
				"dimensions [page], metrics [exits, visits, exit_rate]. Per action: not combinable with visit-level metrics or dimensions.",
			exit: true,
		},
		{
			ID: "exit_rate", Name: "Exit rate", Unit: UnitPercent, GoodDirection: GoodDown, Class: ClassAggregate,
			Description: "Share of the page's visits that ended on it.",
			Details: "Exits divided by visits with a pageview in the row (per page: visits that viewed the page), in percent, " +
				"rounded to 1 decimal. Per action: not combinable with visit-level metrics or dimensions.",
			exit: true,
		},
		{
			ID: goalConversions, Name: "Conversions", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Visits that reached at least one goal.",
			Details: "Visits with at least one action matching any active goal of the queried sites (a pageview path or a custom event name). " +
				"Goals are evaluated on stored events at query time, so a new goal also counts past visits. " +
				"Per goal: goal:<id>:conversions, goal:<id>:conversion_rate and goal:<id>:revenue (value per conversion × conversions, site currency); list_goals shows the ids.",
			goal: &goalSpec{kind: goalConversions},
		},
		{
			ID: goalConversionRate, Name: "Conversion rate", Unit: UnitPercent, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Share of visits that reached at least one goal.",
			Details:     "Conversions divided by visits, in percent, rounded to 1 decimal. Same goal rules as conversions.",
			goal:        &goalSpec{kind: goalConversionRate},
		},
	}

	const visitNote = " Visit-level: taken from the first action of the visit."
	sess := func(id, name, desc, details, col string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Details: details, Type: "string", Class: ClassAggregate, column: col, session: true}
	}
	attr := func(id, name, desc, details, col string) Dimension {
		return sess(id, name, desc, details+visitNote, col)
	}
	ev := func(id, name, desc, details, col string, page bool) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Details: details, Type: "string", Class: ClassAggregate, column: col, page: page}
	}
	dims := []Dimension{
		ev("page", "Page", "URL path without query string or fragment, e.g. /pricing.",
			"Per-page visitors and visits count only visitors/visits with a pageview of that page; under a filter on exceptions, custom "+
				"events or other actions that are no pageviews, those with such an action on the page (an error: where it was raised).", "path", true),
		ev("url", "URL", "Full page URL including query string.",
			"Per-URL visitors and visits count only visitors/visits with a pageview of that URL.", "url", true),
		ev("title", "Page title", "Document title of the page.",
			"Per-title visitors and visits count only visitors/visits with a pageview of that title.", "title", true),
		ev("host", "Host", "Hostname of the page, lowercase, without www.", "Hostname of the page the action happened on.", "host", false),
		{ID: "event_name", Name: "Event name", Type: "string", Class: ClassAggregate, column: "name", rows: "type IN ('event', 'outlink', 'download')",
			Description: "Name of a custom event; for outlinks and downloads the target URL.",
			Details: "Breakdowns by event name read only events, outlinks and downloads: visitors and visits per event are those that " +
				"triggered it, and their total is the visitors with any event. As a filter it matches the action's name (empty for pageviews)."},
		ev("page_status", "Page status", "HTTP status reported for the page, e.g. 404 for not-found pages; empty for normal pages.",
			"The status prop of pageviews: sent by adnek('notfound') or data-404, and by Matomo's 404 title convention. "+
				"Filter page_status = 404 on Pages to list not-found pages.", "if(type = 'pageview', props['status'], '')", true),
		attr("entry_page", "Entry page", "Path of the first page of the visit.", "URL path of the visit's first action.", "entry_path"),
		{ID: "exit_page", Name: "Exit page", Type: "string", Class: ClassAggregate, session: true, agg: "argMaxIf(path, ts, type = 'pageview')",
			Description: "Path of the last page of the visit; visits per exit page are its exits.",
			Details: "URL path of the visit's last pageview (empty for visits without one). Computed per visit from its actions, " +
				"so breakdowns by exit page always use visit counting (pageviews = all pageviews of those visits)."},
		attr("referrer_host", "Referrer", "Website the visitor came from; empty for direct traffic.", "Hostname of the referring website.", "referrer_host"),
		attr("channel", "Channel", "Traffic channel: direct, search, social, ai_assistant, campaign, email, other_websites or own_websites.",
			"Derived from campaign parameters and the referrer. own_websites: the referrer is a page of another website or app of the same "+
				"organization (its domain, tracking host or an allowed host, or a subdomain of one; www. ignored, the most specific "+
				"host wins); a referrer on the visit's own website counts as direct. own_websites is decided at query time, so it also "+
				"applies to past visits. other_websites: any other referring website (0.0.x: website, still accepted in filters).", channelStored),
		// Derived at query time from stored columns (no column of their own): the registrable domain of the
		// referrer of search / social visits, so l.facebook.com and m.facebook.com count as facebook.com.
		attr("search_engine", "Search engine", "Search engine the visit came from, e.g. google.de; empty unless the channel is search.",
			"Registrable domain of the referrer of visits in the search channel.", "if(channel = 'search', cutToFirstSignificantSubdomain(referrer_host), '')"),
		attr("social_network", "Social network", "Social network the visit came from, e.g. facebook.com; empty unless the channel is social.",
			"Registrable domain of the referrer of visits in the social channel.", "if(channel = 'social', cutToFirstSignificantSubdomain(referrer_host), '')"),
		attr("utm_source", "UTM source", "utm_source campaign parameter.", "Campaign source, e.g. newsletter or google.", "utm_source"),
		attr("utm_medium", "UTM medium", "utm_medium campaign parameter.", "Campaign medium, e.g. email or cpc.", "utm_medium"),
		attr("utm_campaign", "UTM campaign", "utm_campaign campaign parameter.", "Campaign name.", "utm_campaign"),
		attr("utm_term", "UTM term", "utm_term campaign parameter.", "Campaign term, usually the paid search keyword.", "utm_term"),
		attr("utm_content", "UTM content", "utm_content campaign parameter.", "Campaign content, used to tell ads or links apart.", "utm_content"),
		attr("country", "Country", "ISO 3166-1 alpha-2 country code, e.g. DE; empty if unknown.", "Resolved from the IP address, which is not stored.", "country"),
		attr("region", "Region", "Region or subdivision name.", "Resolved from the IP address, which is not stored.", "region"),
		attr("city", "City", "City name.", "Resolved from the IP address, which is not stored.", "city"),
		attr("device_type", "Device type", "desktop, mobile, tablet, bot or other.", "Derived from the user agent.", "device_type"),
		attr("os", "Operating system", "Operating system family, e.g. Windows, iOS.", "Derived from the user agent.", "os"),
		attr("browser", "Browser", "Browser family, e.g. Chrome, Firefox.", "Derived from the user agent.", "browser"),
		attr("browser_version", "Browser version", "Browser version.", "Derived from the user agent.", "browser_version"),
		ev("os_version", "OS version", "Operating system with its version, e.g. Windows 11, Android 14, Mac OS X 15.1.",
			"Derived from the user agent, corrected with User-Agent Client Hints where the browser sends them (Windows 11, macOS and Android "+
				"versions that Chromium's reduced user agent hides). Constant within a visit, but read from the actions: visit-level metrics "+
				"such as bounce rate cannot be broken down by it.", "if(os_version = '', '', concat(os, ' ', os_version))", false),
		ev("device_model", "Device model", "Device model, e.g. Pixel 8, SM-S918B, iPhone; empty if unknown.",
			"From User-Agent Client Hints (Android Chromium browsers) or the user agent; recorded since Dec 2026 (ClickHouse 00008). "+
				"Constant within a visit, but read from the actions: visit-level metrics such as bounce rate cannot be broken down by it.", "device_model", false),
		attr("screen", "Screen size", "Screen resolution, e.g. 1920x1080.", "Reported by the tracker.", "screen"),
		attr("language", "Language", "Browser language, e.g. de-DE.", "Preferred language reported by the browser.", "language"),
		sess("site", "Site", "Site id, for breakdowns across several sites.", "Numeric site id as text; see list_sites for names.", "toString(site_id)"),
		ev("consent", "Consent", "consented or anonymous: whether the action was sent with the visitor's consent.",
			"consented: sent after adnek('setConsent', true), with a persistent visitor id; anonymous: cookieless counting. "+
				"Constant within a visit (a consent change starts a new visit). Consent rate = consented visits / all visits. "+
				"Sites in cookieless mode store every action as anonymous.", "if(consent > 0, 'consented', 'anonymous')", false),
	}
	metrics, dims = append(metrics, ecommerceMetrics()...), append(dims, ecommerceDimensions()...)
	dims = append(dims, engagementDimensions()...)
	metrics, dims = append(metrics, trackingMetrics()...), append(dims, trackingDimensions()...) // tracking.go
	metrics, dims = append(metrics, appMetrics()...), append(dims, appDimensions()...)           // apps.go
	metrics = append(metrics, activeMetrics()...)                                                // active.go
	dims = append(dims, customChannelDimension())                                                // channels.go
	c := &Catalog{metrics: metrics, dimensions: dims, metricByID: map[string]Metric{}, dimByID: map[string]Dimension{},
		visitGap: 30 * time.Minute} // the ADNEK_SESSION_TIMEOUT default
	for _, m := range metrics {
		c.metricByID[m.ID] = m
	}
	for i := range dims {
		if dims[i].Sensitivity == "" {
			dims[i].Sensitivity = SensitivityAggregate
		}
		c.dimByID[dims[i].ID] = dims[i]
	}
	return c
}

// Metrics lists all metrics.
func (c *Catalog) Metrics() []Metric { return append([]Metric(nil), c.metrics...) }

// Dimensions lists all dimensions, including the documentation entry for dynamic custom properties.
func (c *Catalog) Dimensions() []Dimension {
	return append(append([]Dimension(nil), c.dimensions...), Dimension{
		ID:          propsPrefix + "<key>",
		Name:        "Custom property",
		Description: "Custom property sent by the tracker, e.g. props.plan.",
		Details: "Replace <key> with the property name (letters, digits, _ . -, max 64 chars). Event-level: cannot be combined with visit-level metrics. " +
			"Numeric values: the metrics sum:props.<key> and avg:props.<key> read the property as a number (other values are skipped). " +
			"GET /api/v1/sites/{id}/event-props lists the keys seen in the last 30 days.",

		Type:        "string",
		Sensitivity: SensitivityAggregate,
		Class:       ClassAggregate,
	}, Dimension{
		ID:          visitPropsPrefix + "<key>",
		Name:        "Custom property per visit",
		Description: "First non-empty value of a custom property in the visit, e.g. visit_props.plan.",
		Details: "Visit-scoped custom dimension (list_custom_dimensions): every visit takes the first non-empty value of the property, " +
			"so visits, bounce rate and visit duration break down by it. Visits without the property show an empty value.",
		Type:        "string",
		Sensitivity: SensitivityAggregate,
		Class:       ClassAggregate,
	})
}

// errorProps are the reserved props in which an exception carries its text (message, backend route, release,
// environment): as props.<key> or visit_props.<key> they are class error_text, like exception_type.
var errorProps = []string{event.PropMessage, event.PropRoute, event.PropRelease, event.PropEnv}

// propClass is the data class of the custom property key: error_text for errorProps, else aggregate. A property is
// classed by its key only (and the metrics sum:/avg:props.<key> are aggregate): adnek cannot tell what a site puts in it.
func propClass(key string) string {
	if slices.Contains(errorProps, key) {
		return ClassErrorText
	}
	return ClassAggregate
}

// dimension resolves a dimension id to its catalog entry (column = trusted SQL expression) and bound args.
func (c *Catalog) dimension(id string) (d Dimension, args []any, ok bool) {
	if key, isProp := strings.CutPrefix(id, propsPrefix); isProp {
		if !sites.PropKeyRe.MatchString(key) {
			return Dimension{}, nil, false
		}
		return Dimension{ID: id, Type: "string", Class: propClass(key), column: "props[?]"}, []any{key}, true
	}
	if key, isVisit := strings.CutPrefix(id, visitPropsPrefix); isVisit { // tracking.go
		if !sites.PropKeyRe.MatchString(key) {
			return Dimension{}, nil, false
		}
		d := visitPropDimension(id, key)
		d.Class = propClass(key)
		return d, nil, true
	}
	if id == customChannelDim { // channels.go: the org's rules over the (network-aware) channel
		return c.customChannel(), nil, true
	}
	if d, ok := c.networkDimension(id); ok { // network.go: own_websites channel, internal network dimensions
		return d, nil, true
	}
	d, ok = c.dimByID[id]
	return d, nil, ok
}
