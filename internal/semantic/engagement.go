package semantic

import (
	"strconv"
	"strings"
	"time"
)

// Engagement dimensions: time of day, weekday, visit duration and actions buckets,
// bounced vs engaged, new vs returning and the visit number. They are visit-level and computed at query time in
// the outer session-mode query from the visit rows (s_start, s_dur, s_actions of sessionInner / sessionRow), so
// they work on both session sources and need no column of their own. {tz} is replaced by the query timezone.

// historyLookback bounds how far back new vs returning and the visit number look for a visitor's earlier visits.
// ponytail: a fixed year; per-site retention (or a first-seen table written by ingest) if longer history matters.
const historyLookback = 365 * 24 * time.Hour

func engagementDimensions() []Dimension {
	hours := make([]string, 24)
	for i := range hours {
		hours[i] = strconv.Itoa(100 + i)[1:] // 00 … 23
	}
	vd := func(id, name, desc, details, expr string, values []string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Type: "string", Class: ClassAggregate, session: true, visit: expr, Values: values,
			Details: details + " Visit-level, computed per visit at query time: combines with visit-level dimensions and metrics only."}
	}
	const cookieless = " Cookieless visitor ids rotate daily, so a cookieless visitor is returning only within the same day; " +
		"visitors with a consented id (cookie or user id) are recognised for up to a year."
	return []Dimension{
		vd("visit_hour", "Hour of day", "Hour the visit started, 00-23, in the query timezone (use the site's).",
			"Local hour of the visit's first action in the query timezone.", "formatDateTime(s_start, '%H', {tz})", hours),
		vd("visit_weekday", "Weekday", "Weekday the visit started (Monday-Sunday), in the query timezone.",
			"Weekday of the visit's first action in the query timezone.", "dateName('weekday', s_start, {tz})",
			[]string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}),
		vd("visit_duration", "Visit duration", "Time between the first and last action of the visit, in buckets.",
			"Buckets of (last action time - first action time); one-action visits are 0-10 s.",
			"multiIf(s_dur < 10, '0-10 s', s_dur < 30, '10-30 s', s_dur < 60, '30-60 s', s_dur < 120, '1-2 min', "+
				"s_dur < 240, '2-4 min', s_dur < 420, '4-7 min', s_dur < 600, '7-10 min', s_dur < 900, '10-15 min', "+
				"s_dur < 1800, '15-30 min', '30+ min')",
			[]string{"0-10 s", "10-30 s", "30-60 s", "1-2 min", "2-4 min", "4-7 min", "7-10 min", "10-15 min", "15-30 min", "30+ min"}),
		vd("visit_actions", "Actions per visit", "Number of actions (pageviews, events, outlinks, downloads) in the visit, in buckets.",
			"Buckets of the visit's action count, always the whole visit (also under page filters).",
			"multiIf(s_actions <= 5, toString(s_actions), s_actions <= 7, '6-7', s_actions <= 10, '8-10', "+
				"s_actions <= 14, '11-14', s_actions <= 20, '15-20', '21+')",
			[]string{"1", "2", "3", "4", "5", "6-7", "8-10", "11-14", "15-20", "21+"}),
		vd("engagement", "Engagement", "engaged: the visit has more than one action; bounced: exactly one.",
			"The split behind bounce_rate: bounced visits / all visits = bounce rate.",
			"if(s_actions > 1, 'engaged', 'bounced')", []string{"engaged", "bounced"}),
		// ponytail: one timing signal; add engaged time or input once visit rows carry them (visits table).
		vd("visit_bot", "Suspected bot", "suspected: 3 or more actions within 1 second, faster than a person clicks; "+
			"not suspected: every other visit.",
			"Known bots are dropped by user agent at collection; this flags the rest by behaviour: headless browsers with a "+
				"browser user agent, uptime checks, prefetchers. Filter visit_bot = not suspected to leave them out.",
			"if(s_actions >= 3 AND s_dur < 1, 'suspected', 'not suspected')", []string{"suspected", "not suspected"}),
		withHistory(vd("visitor_type", "New vs returning", "new: the visitor's first visit; returning: the visitor visited before.",
			"A visit is returning when its visitor has an earlier visit on the queried sites within the last year."+cookieless,
			"if(s_visitno = 1, 'new', 'returning')", []string{"new", "returning"})),
		withHistory(vd("visit_number", "Visit number", "Which visit of its visitor this is (1 = first visit), in buckets.",
			"Earlier visits of the visitor on the queried sites within the last year, plus one."+cookieless,
			"multiIf(s_visitno <= 5, toString(s_visitno), s_visitno <= 10, '6-10', s_visitno <= 20, '11-20', "+
				"s_visitno <= 50, '21-50', '51+')",
			[]string{"1", "2", "3", "4", "5", "6-10", "11-20", "21-50", "51+"})),
	}
}

func withHistory(d Dimension) Dimension { d.history = true; return d }

// filterDims lists the dimension ids of fs.
func filterDims(fs []Filter) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Dimension
	}
	return out
}

// visitExpr returns the trusted SQL of a visit dimension for the (validated, harmless) timezone tz.
func visitExpr(d Dimension, tz string) string { return strings.ReplaceAll(d.visit, "{tz}", "'"+tz+"'") }

// withVisitNumber wraps a session-mode source (one row per visit) so its rows also carry s_visitno, the visit's
// number among its visitor's visits on the sites since historyLookback before start. The earlier visits come
// from the visits table (events under RawOnly), grouped per visit instead of read with FINAL; only visitors of
// visits in [start, end) are looked up. Returns the new source and the args appended after the source's own.
func (c *Catalog) withVisitNumber(source string, orgID uint32, siteIDs []uint32, start, end time.Time) (string, []any) {
	table, ts := "visits", "start"
	if c.raw {
		table, ts = "events", "ts"
	}
	scope := "org_id = ? AND site_id IN (" + placeholders(len(siteIDs)) + ") AND " + ts + " >= ? AND " + ts + " < ? AND " + linked // visitless events are no visit
	scopeArgs := func(lo, hi time.Time) []any {
		a := []any{orgID}
		for _, s := range siteIDs {
			a = append(a, s)
		}
		return append(a, lo, hi)
	}
	hist := "(SELECT visitor_id AS h_visitor, groupArray(st) AS h_starts FROM (SELECT visitor_id, session_id, min(" + ts + ") AS st FROM " +
		table + " WHERE " + scope + " AND visitor_id IN (SELECT visitor_id FROM " + table + " WHERE " + scope + ")" +
		" GROUP BY visitor_id, session_id) GROUP BY visitor_id)"
	src := "(SELECT *, arrayCount(x -> x < s_start, h_starts) + 1 AS s_visitno FROM " + source +
		" AS v LEFT JOIN " + hist + " AS h ON v.s_visitor = h.h_visitor)"
	return src, append(scopeArgs(start.Add(-historyLookback), end), scopeArgs(start, end)...)
}
