package semantic

import (
	"fmt"
	"strings"
)

// Tracking extensions: site search, time on page, Web Vitals, content tracking, user ids
// and visit-scoped custom dimensions. All read stored columns and the reserved props the collector writes
// (internal/event), so they need no column of their own.

// UnitMilliseconds values are durations in milliseconds (Web Vitals).
const UnitMilliseconds = "milliseconds"

// visitPropsPrefix marks visit-scoped custom dimensions ("visit_props.plan"): the visit's first non-empty value of
// the prop, so a value set once (e.g. after login) describes the whole visit.
const visitPropsPrefix = "visit_props."

const (
	searchRows  = "type IN ('pageview', 'search') AND props['search'] != ''"
	contentRows = "type IN ('content_impression', 'content_interaction')"
	// searchKey identifies one search: repeated searches for the same keyword in one visit count once (pagination,
	// reloads, and a search tracked both by its URL parameter and by adnek('search')).
	searchKey = "(session_id, props['search'])"
)

// vital describes a Web Vital and its web.dev thresholds (good ≤ good, poor > poor, at the 75th percentile).
type vital struct {
	key, name, unit, digits string
	good, poor              float64
}

var vitals = []vital{
	{"lcp", "Largest Contentful Paint", UnitMilliseconds, "0", 2500, 4000},
	{"inp", "Interaction to Next Paint", UnitMilliseconds, "0", 200, 500},
	{"cls", "Cumulative Layout Shift", UnitRatio, "3", 0.1, 0.25},
	{"fcp", "First Contentful Paint", UnitMilliseconds, "0", 1800, 3000},
	{"ttfb", "Time to First Byte", UnitMilliseconds, "0", 800, 1800},
}

// engagedMS is the engaged time of the page_engagement rows: per pageview the largest report (they carry the running
// total and the tracker's page id in name); reports without a page id (trackers before
// the heartbeat sent the time since the last report) are summed. ponytail: maxMap holds a key per pageview of the
// group; fine for site-sized groups, use a pre-aggregated table if whole-org totals over years get too heavy.
const engagedMS = "arraySum(maxMapIf([" + engagedKey + "], [toUInt64(duration_ms)], type = 'page_engagement').2)"

// engagedKey identifies the pageview of a page_engagement row; engagedPageviews counts the pageviews that sent a
// time report. ponytail: a report without a page id (old tracker) counts as its own pageview, which only
// underestimates; such trackers are gone after one deploy.
const (
	engagedKey       = "if(name = '', cityHash64(event_id), cityHash64(session_id, name))"
	engagedPageviews = "uniqExactIf(" + engagedKey + ", type = 'page_engagement')"
)

// Scroll depth: page_engagement rows carry the deepest scroll of their pageview so far in props.scroll (0-100 %,
// with the heartbeat, i.e. the Behavior feature). Per pageview the largest report counts, as for engaged time.
const (
	scrollRows = "type = 'page_engagement' AND mapContains(props, 'scroll')"
	scrollMax  = "maxMapIf([" + engagedKey + "], [toFloat64OrZero(props['scroll'])], " + scrollRows + ").2"
	// scrollVisit is the deepest scroll of a visit, over all its pages.
	scrollVisit = "maxIf(toFloat64OrZero(props['scroll']), " + scrollRows + ")"
)

// vitalRows are the page_engagement rows that carry a value of vital key (trusted SQL; keys are constants).
func vitalRows(key string) string {
	return "type = 'page_engagement' AND mapContains(props, '" + key + "')"
}

func trackingMetrics() []Metric {
	const perAction = " Per action: cannot be combined with visit-level metrics or dimensions."
	ms := []Metric{
		{
			ID: "searches", Name: "Searches", Unit: UnitCount, GoodDirection: GoodNeutral, Class: ClassAggregate,
			Description: "Site searches; repeated searches for one keyword in a visit count once.",
			Details: "Pageviews whose URL carries one of the site's search parameters (Settings › Site search), adnek('search', …) " +
				"and Matomo's search requests. A keyword searched several times in one visit counts once." + perAction,
			expr: "uniqExactIf(" + searchKey + ", " + searchRows + ")",
		},
		{
			ID: "search_visits", Name: "Visits with search", Unit: UnitCount, GoodDirection: GoodNeutral, Class: ClassAggregate,
			Description: "Visits with at least one site search.",
			Details:     "Visits that contain a search (see searches)." + perAction,
			expr:        "uniqIf(session_id, " + searchRows + ")",
		},
		{
			ID: "searches_per_visit", Name: "Searches per visit", Unit: UnitRatio, GoodDirection: GoodNeutral, Class: ClassAggregate,
			Description: "Average searches per visit that searched.",
			Details:     "searches divided by search_visits, rounded to 2 decimals." + perAction,
			expr:        "round(uniqExactIf(" + searchKey + ", " + searchRows + ") / greatest(uniqIf(session_id, " + searchRows + "), 1), 2)",
		},
		{
			ID: "no_result_searches", Name: "Searches without results", Unit: UnitCount, GoodDirection: GoodDown, Class: ClassAggregate,
			Description: "Searches that reported 0 results.",
			Details: "Searches sent with a result count of 0 (adnek('search', keyword, category, 0) or Matomo's search_count=0). " +
				"Searches detected from the URL carry no count and never count here." + perAction,
			expr: "uniqExactIf(" + searchKey + ", " + searchRows + " AND props['search_count'] = '0')",
		},
		{
			ID: "avg_time_on_page", Name: "Avg. time on page", Unit: UnitSeconds, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Average engaged (visible) time per pageview.",
			Details: "Engaged time reported by the tracker when a page is hidden or left and by its heartbeat (only while the tab is visible, at most 30 minutes per page), " +
				"divided by the pageviews that sent a report, in whole seconds. Reports of one pageview repeat its running total, so the largest counts. " +
				"Pageviews without a report (closed before the tracker loaded, Matomo snippets, imported data) are left out; " +
				"null (not measured) when no pageview sent one." + perAction,
			expr: "if(" + engagedPageviews + " = 0, nan, round(" + engagedMS + " / 1000 / " + engagedPageviews + "))",
		},
		{
			ID: "avg_scroll_depth", Name: "Avg. scroll depth", Unit: UnitPercent, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "How far down the page visitors scrolled, on average per pageview.",
			Details: "The deepest scroll position of each pageview (bottom of the viewport in percent of the page height; a page that fits " +
				"the screen is 100), averaged over the pageviews that reported it, in whole percent. Reported with the engaged time when the " +
				"Behavior feature is on (the snippet's heartbeat); null (not measured) when no pageview reported it." + perAction,
			expr: "if(countIf(" + scrollRows + ") = 0, nan, round(arrayAvg(" + scrollMax + ")))",
		},
		{
			ID: "content_impressions", Name: "Content impressions", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Content blocks seen (at least half visible), once per block and pageview.",
			Details:     "Elements marked with data-adnek-content that became visible, or adnek('content', 'impression', …)." + perAction,
			expr:        "countIf(type = 'content_impression')",
		},
		{
			ID: "content_interactions", Name: "Content interactions", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Clicks on tracked content blocks.",
			Details:     "Clicks inside elements marked with data-adnek-content, or adnek('content', 'interaction', …)." + perAction,
			expr:        "countIf(type = 'content_interaction')",
		},
		{
			ID: "content_interaction_rate", Name: "Interaction rate", Unit: UnitPercent, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Content interactions per impression.",
			Details:     "content_interactions divided by content_impressions, in percent, rounded to 1 decimal." + perAction,
			expr:        "round(100 * countIf(type = 'content_interaction') / greatest(countIf(type = 'content_impression'), 1), 1)",
		},
		{
			ID: "vitals_samples", Name: "Page loads measured", Unit: UnitCount, GoodDirection: GoodNeutral, Class: ClassAggregate,
			Description: "Page loads that reported Web Vitals.",
			Details: "page_engagement reports with at least one Web Vital (sent once per page load when Web Vitals are enabled in the snippet)." +
				perAction,
			expr: "countIf(type = 'page_engagement' AND (mapContains(props, 'lcp') OR mapContains(props, 'cls') OR mapContains(props, 'inp')))",
		},
		{
			ID: "users", Name: "Users", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Distinct user ids (adnek('setUserId')) in the period.",
			Details: "Distinct pseudonymised user ids. Only sites with user ids enabled keep them, and only for events with consent." +
				perAction,
			expr: "uniqIf(user_id, user_id != '' AND " + linked + ")",
		},
		{
			ID: "user_visits", Name: "Visits with user id", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassAggregate,
			Description: "Visits with at least one action that carried a user id.",
			Details:     "Visits of signed-in visitors (see users)." + perAction,
			expr:        "uniqIf(session_id, user_id != '' AND " + linked + ")",
		},
	}
	for _, v := range vitals {
		rows := vitalRows(v.key)
		ms = append(ms, Metric{
			ID: v.key + "_p75", Name: strings.ToUpper(v.key) + " (p75)", Unit: v.unit, GoodDirection: GoodDown, Class: ClassAggregate,
			Description: v.name + " at the 75th percentile of page loads.",
			Details: fmt.Sprintf("75th percentile of the %s values reported by real visitors (Web Vitals, adnek-ext.js). web.dev rates it good up to %g "+
				"and poor above %g. null (not measured) when no page load reported it.", v.name, v.good, v.poor) + perAction,
			expr: "if(countIf(" + rows + ") = 0, nan, round(quantileIf(0.75)(toFloat64OrZero(props['" + v.key + "']), " + rows + "), " + v.digits + "))",
		})
	}
	return ms
}

func trackingDimensions() []Dimension {
	rowDim := func(id, name, desc, details, col, rows string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Details: details, Type: "string", Class: ClassAggregate, column: col, rows: rows}
	}
	dims := []Dimension{
		rowDim("search_keyword", "Search keyword", "Keyword of a site search.",
			"Breakdowns read only searches: visitors and visits per keyword are those that searched it.", "props['search']", searchRows),
		rowDim("search_no_result", "Keyword without results", "Keyword of a search that reported 0 results.",
			"Reads only searches sent with a result count of 0.", "props['search']", searchRows+" AND props['search_count'] = '0'"),
		rowDim("search_category", "Search category", "Category of a site search, e.g. a shop section; empty when none was sent.",
			"The category of adnek('search', keyword, category) or Matomo's search_cat.", "props['search_cat']", searchRows),
		rowDim("content_name", "Content name", "Name of a tracked content block, e.g. Hero banner.",
			"data-adnek-content of the block (or its name in adnek('content', …)). Reads only content impressions and interactions.",
			"props['content_name']", contentRows),
		rowDim("content_piece", "Content piece", "What the block showed, e.g. an image or a headline.",
			"data-adnek-content-piece, by default the src of the block's first image. Reads only content events.", "props['content_piece']", contentRows),
		rowDim("content_target", "Content target", "Where the block leads, e.g. a URL.",
			"data-adnek-content-target, by default the href of the block's first link. Reads only content events.", "props['content_target']", contentRows),
	}
	for _, v := range vitals[:3] { // the Core Web Vitals
		rows := vitalRows(v.key)
		val := "toFloat64OrZero(props['" + v.key + "'])"
		d := rowDim(v.key+"_rating", strings.ToUpper(v.key)+" rating",
			fmt.Sprintf("web.dev rating of each page load's %s: good, needs_improvement or poor.", v.name),
			fmt.Sprintf("good up to %g, poor above %g. Reads only page loads that reported it; combine with vitals_samples.", v.good, v.poor),
			fmt.Sprintf("multiIf(%s <= %g, 'good', %s <= %g, 'needs_improvement', 'poor')", val, v.good, val, v.poor), rows)
		d.Values = []string{"good", "needs_improvement", "poor"}
		dims = append(dims, d)
	}
	uid := rowDim("user_id", "User ID", "Pseudonymised user id (64 hex characters); never the raw id.",
		"HMAC-SHA256 of the id sent with adnek('setUserId') under the server secret, per site. Reads only actions with a user id. "+
			"Visitor-level: needs visits:read.", "user_id", "user_id != ''")
	uid.Sensitivity, uid.Class = SensitivityVisitor, ClassVisitor
	signedIn := Dimension{ID: "signed_in", Name: "Signed in", Type: "string", Class: ClassAggregate, session: true,
		agg: "if(countIf(user_id != '') > 0, 'yes', 'no')", Values: []string{"yes", "no"},
		Description: "yes: the visit has an action with a user id (a signed-in visitor); no: it has none.",
		Details: "Computed per visit from its actions: a visit that signs in halfway is yes as a whole. Filter signed_in = yes " +
			"for logged-in users. Only sites with user ids enabled keep them, and only for events with consent."}
	return append(dims, uid, signedIn, scrollDimension())
}

// scrollDimension buckets the deepest scroll of each visit (scrollVisit); visits without a report are empty.
func scrollDimension() Dimension {
	m := scrollVisit
	return Dimension{ID: "scroll_depth", Name: "Scroll depth", Type: "string", Class: ClassAggregate, session: true,
		Description: "Deepest scroll position the visit reached on any of its pages, in buckets.",
		Details: "Buckets of the visit's deepest scroll depth (see avg_scroll_depth); empty for visits that reported none (Behavior " +
			"feature off, apps, other trackers). Computed per visit from its actions: combines with visit counting only.",
		agg: "if(countIf(" + scrollRows + ") = 0, '', multiIf(" + m + " < 25, '0-24%', " + m + " < 50, '25-49%', " + m + " < 75, '50-74%', " +
			m + " < 100, '75-99%', '100%'))",
		Values: []string{"0-24%", "25-49%", "50-74%", "75-99%", "100%"}}
}

// visitPropDimension returns the visit-scoped custom dimension of a prop key (validated by sites.PropKeyRe, so it is safe
// as a SQL string literal).
func visitPropDimension(id, key string) Dimension {
	col := "props['" + key + "']"
	return Dimension{ID: id, Type: "string", Class: ClassAggregate, session: true, column: col, agg: "argMinIf(" + col + ", ts, " + col + " != '')"}
}
