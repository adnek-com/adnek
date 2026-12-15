package semantic

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// innerMatch is the per-visit subquery head of session mode whose action counters count only actions
// matching m; inner counts all actions.
func innerMatch(m string) string {
	if m != "" {
		m = " AND (" + m + ")"
	}
	return "SELECT session_id, any(visitor_id) AS s_visitor, min(ts) AS s_start, countIf(type NOT IN ('product_view', 'page_engagement', 'content_impression', 'app_install', 'app_update', 'refund', 'form', 'media', 'exception')) AS s_actions," +
		" countIf(type = 'pageview'" + m + ") AS s_pv, countIf(type = 'event'" + m + ") AS s_ev, countIf(type = 'outlink'" + m + ") AS s_ol," +
		" countIf(type = 'download'" + m + ") AS s_dl, (toUnixTimestamp64Milli(max(ts)) - toUnixTimestamp64Milli(min(ts))) / 1000 AS s_dur," +
		" countIf(type = 'order') AS s_ord, countIf(type = 'cart_update') AS s_cart, sumIf(revenue, type IN ('order', 'refund')) AS s_rev" +
		", countIf(type = 'app_install'" + m + ") AS s_inst, countIf(type = 'app_update'" + m + ") AS s_upd, countIf(type = 'exception'" + m + ") AS s_exc," +
		" countIf(type = 'exception' AND props['fatal'] = '1'" + m + ") AS s_crash, countIf(type = 'exception' AND props['fatal'] = '1') AS s_crashed"
}

var inner = innerMatch("")

// sessionsFrom is the session-mode source over the visits table for dimension columns cols and the visit-level
// filter SQL filter ("" or " AND ..."), with the default 30-minute visit gap.
func sessionsFrom(filter string, cols ...string) string {
	row := "SELECT session_id, visitor_id AS s_visitor, start AS s_start, actions AS s_actions, pageviews AS s_pv, events AS s_ev, outlinks AS s_ol, downloads AS s_dl," +
		" (toUnixTimestamp64Milli(end) - toUnixTimestamp64Milli(start)) / 1000 AS s_dur, orders AS s_ord, carts AS s_cart, revenue AS s_rev" +
		", installs AS s_inst, updates AS s_upd, exceptions AS s_exc, crashes AS s_crash, crashes AS s_crashed"
	merged := "SELECT session_id, any(visitor_id) AS s_visitor, min(start) AS s_start, sum(actions) AS s_actions, sum(pageviews) AS s_pv, sum(events) AS s_ev, sum(outlinks) AS s_ol, sum(downloads) AS s_dl," +
		" (toUnixTimestamp64Milli(max(end)) - toUnixTimestamp64Milli(min(start))) / 1000 AS s_dur, sum(orders) AS s_ord, sum(carts) AS s_cart, sum(revenue) AS s_rev" +
		", sum(installs) AS s_inst, sum(updates) AS s_upd, sum(exceptions) AS s_exc, sum(crashes) AS s_crash, sum(crashes) AS s_crashed"
	for i, c := range cols {
		row += ", " + c + " AS d" + string(rune('0'+i))
		merged += ", any(" + c + ") AS d" + string(rune('0'+i))
	}
	const edge = "(toUnixTimestamp(start) % 86400 < 1800 OR toUnixTimestamp(end) % 86400 >= 84600)"
	scope := " FROM visits FINAL WHERE org_id = ? AND site_id IN (?) AND start >= ? AND start < ?"
	if len(cols) > 0 && cols[0] == "toString(site_id)" {
		scope = strings.Replace(scope, "IN (?)", "IN (?, ?)", 1)
	}
	return "(" + row + scope + " AND NOT " + edge + filter + " UNION ALL " + merged + scope + " AND " + edge + filter +
		" GROUP BY session_id HAVING s_start >= ? AND s_start < ?)"
}

func TestCompile(t *testing.T) {
	cat := DefaultCatalog()
	const inj = "x') > 0 OR 1=1 --"
	day1 := []any{uint32(7), uint32(1), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")}
	// session mode reads a day around the range (WHERE) and keeps visits starting in it (HAVING)
	day1Visits := []any{uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")}
	// session mode over the visits table: visits within a day of the range, then stitched visits starting in it
	day1Sessions := append(day1[:4:4], uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"))
	tests := []struct {
		name     string
		raw      bool // compile with RawOnly
		q        Query
		wantSQL  string
		wantArgs []any
	}{
		{
			// Every metric has a per-visit form: counted in session mode (perVisit), like next to bounce_rate.
			name:    "visitors and pageviews count visits",
			q:       Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{"visitors", "pageviews"}},
			wantSQL: "SELECT uniq(s_visitor) AS m0, sum(s_pv) AS m1 FROM " + sessionsFrom("") + " ORDER BY m0 DESC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), utc("2026-01-01T00:00:00Z"), utc("2026-02-01T00:00:00Z"),
				uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-02-02T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-02-01T00:00:00Z")},
		},
		{
			name: "timeseries in timezone",
			q: Query{SiteIDs: []uint32{1, 2}, From: "2026-07-01", To: "2026-07-07", Timezone: "Europe/Berlin",
				Metrics: []string{"visitors"}, Dimensions: []string{"host"}, Interval: "day"},
			wantSQL:  "SELECT toDate(ts, 'Europe/Berlin') AS t, host AS d0, uniqIf(visitor_id, session_id != 0) AS m0 FROM events WHERE org_id = ? AND site_id IN (?, ?) AND ts >= ? AND ts < ? GROUP BY t, d0 ORDER BY t ASC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), uint32(2), utc("2026-06-30T22:00:00Z"), utc("2026-07-07T22:00:00Z")},
		},
		{
			name: "dst change inside range",
			q: Query{SiteIDs: []uint32{1}, From: "2026-03-28", To: "2026-03-29", Timezone: "Europe/Berlin",
				Metrics: []string{"visits"}},
			wantSQL: "SELECT count() AS m0 FROM " + sessionsFrom("") + " ORDER BY m0 DESC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), utc("2026-03-27T23:00:00Z"), utc("2026-03-29T22:00:00Z"),
				uint32(7), uint32(1), utc("2026-03-26T23:00:00Z"), utc("2026-03-30T22:00:00Z"), utc("2026-03-27T23:00:00Z"), utc("2026-03-29T22:00:00Z")},
		},
		{
			name: "dimensions filters sort limit",
			q: Query{
				SiteIDs: []uint32{3}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"pageviews", "views_per_visit"}, Dimensions: []string{"page", "props.plan"},
				Filters: []Filter{
					{Dimension: "country", Op: "in", Values: []string{"DE", "AT"}},
					{Dimension: "props.tier", Op: "eq", Values: []string{"gold"}},
					{Dimension: "page", Op: "contains", Values: []string{"blog"}},
					{Dimension: "title", Op: "not_contains", Values: []string{"x"}},
					{Dimension: "url", Op: "starts_with", Values: []string{"https://"}},
					{Dimension: "channel", Op: "neq", Values: []string{"direct"}},
					{Dimension: "browser", Op: "not_in", Values: []string{"IE"}},
				},
				Sort:  []Sort{{Field: "props.plan"}, {Field: "pageviews", Desc: true}},
				Limit: 10,
			},
			wantSQL: "SELECT path AS d0, props[?] AS d1, countIf(type = 'pageview') AS m0, round(countIf(type = 'pageview') / greatest(uniqIf(session_id, type = 'pageview'), 1), 2) AS m1 FROM events" +
				" WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND country IN (?, ?) AND props[?] = ? AND position(path, ?) > 0 AND position(title, ?) = 0 AND startsWith(url, ?) AND if(channel = 'website', 'other_websites', channel) != ? AND browser NOT IN (?)" +
				" GROUP BY d0, d1 HAVING countIf(type = 'pageview') > 0 ORDER BY d1 ASC, m0 DESC LIMIT 10",
			wantArgs: []any{"plan", uint32(7), uint32(3), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"),
				"DE", "AT", "tier", "gold", "blog", "x", "https://", "direct", "IE"},
		},
		{
			name: "injection attempts stay in args",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"events"},
				Dimensions: []string{"event_name"},
				Filters:    []Filter{{Dimension: "event_name", Op: "eq", Values: []string{"x' OR 1=1 --"}}},
				Sort:       []Sort{{Field: "event_name", Desc: true}}, Interval: "hour"},
			wantSQL:  "SELECT toStartOfHour(ts, 'UTC') AS t, name AS d0, countIf(type = 'event') AS m0 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type IN ('event', 'outlink', 'download') AND name = ? GROUP BY t, d0 ORDER BY d0 DESC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"), "x' OR 1=1 --"},
		},
		{
			name: "page-scoped visitors and visits count pageview rows only",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"visitors", "visits", "pageviews", "events"}, Dimensions: []string{"page"}},
			wantSQL: "SELECT path AS d0, uniqIf(visitor_id, type = 'pageview') AS m0, uniqIf(session_id, type = 'pageview') AS m1, countIf(type = 'pageview') AS m2, countIf(type = 'event') AS m3" +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? GROUP BY d0 HAVING countIf(type = 'pageview') > 0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: day1,
		},
		{
			name: "an exception filter reads no pageviews: per-page visitors and visits are those with the error there",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"exceptions", "visitors", "visits", "exception_visitors"},
				Dimensions: []string{"page"}, Filters: []Filter{{Dimension: "exception_fingerprint", Op: "eq", Values: []string{"0123456789abcdef"}}}},
			wantSQL: "SELECT path AS d0, countIf(type = 'exception') AS m0, uniqIf(visitor_id, session_id != 0) AS m1, uniqIf(session_id, session_id != 0) AS m2, uniqIf(visitor_id, type = 'exception') AS m3" +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND props['fingerprint'] = ? GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: append(day1[:4:4], "0123456789abcdef"),
		},
		{
			name: "grouped by an exception dimension under a page filter: no page scope either",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"},
				Dimensions: []string{"exception_type"}, Filters: []Filter{{Dimension: "page", Op: "eq", Values: []string{"/pay"}}}},
			wantSQL: "SELECT name AS d0, uniqIf(visitor_id, session_id != 0) AS m0" +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND type = 'exception' AND path = ? GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: append(day1[:4:4], "/pay"),
		},
		{
			name: "a negative or empty exception filter keeps pageviews: page-scoped as before",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"}, Dimensions: []string{"page"},
				Filters: []Filter{{Dimension: "exception_fingerprint", Op: "neq", Values: []string{"0123456789abcdef"}}, {Dimension: "exception_env", Op: "eq", Values: []string{""}}}},
			wantSQL: "SELECT path AS d0, uniqIf(visitor_id, type = 'pageview') AS m0" +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND props['fingerprint'] != ? AND props['env'] = ? GROUP BY d0 HAVING countIf(type = 'pageview') > 0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: append(day1[:4:4], "0123456789abcdef", ""),
		},
		{
			name: "url and title are page-scoped too",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"visitors"}, Dimensions: []string{"url", "title"}},
			wantSQL:  "SELECT url AS d0, title AS d1, uniqIf(visitor_id, type = 'pageview') AS m0 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? GROUP BY d0, d1 HAVING countIf(type = 'pageview') > 0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: day1,
		},
		{
			name: "page filter scopes visitors without a page dimension",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors", "views_per_visit"},
				Dimensions: []string{"host"}, Filters: []Filter{{Dimension: "page", Op: "eq", Values: []string{"/pricing"}}}},
			wantSQL: "SELECT host AS d0, uniqIf(visitor_id, type = 'pageview') AS m0, round(countIf(type = 'pageview') / greatest(uniqIf(session_id, type = 'pageview'), 1), 2) AS m1" +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND path = ? GROUP BY d0 ORDER BY m0 DESC LIMIT 100",
			wantArgs: append(day1[:4:4], "/pricing"),
		},
		{
			// Not page-scoped; event_name reads event rows only, so its visitors are those who triggered the event.
			name: "host is not scoped, event_name reads event rows only",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"},
				Dimensions: []string{"host", "event_name"}},
			wantSQL: "SELECT host AS d0, name AS d1, uniqIf(visitor_id, session_id != 0) AS m0 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ?" +
				" AND type IN ('event', 'outlink', 'download') GROUP BY d0, d1 ORDER BY m0 DESC LIMIT 100",
			wantArgs: day1,
		},
		{
			name: "entry_page and site count visits",
			q: Query{SiteIDs: []uint32{1, 2}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"},
				Dimensions: []string{"site", "entry_page", "utm_term", "utm_content"},
				Filters:    []Filter{{Dimension: "site", Op: "eq", Values: []string{"2"}}}},
			wantSQL: "SELECT d0, d1, d2, d3, uniq(s_visitor) AS m0 FROM " + sessionsFrom(" AND toString(site_id) = ?", "toString(site_id)", "entry_path", "utm_term", "utm_content") +
				" GROUP BY d0, d1, d2, d3 ORDER BY m0 DESC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), uint32(2), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"), "2",
				uint32(7), uint32(1), uint32(2), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), "2", utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")},
		},
		{
			name:     "totals with grouping",
			q:        Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"}, Dimensions: []string{"country"}, Totals: true, Limit: 5},
			wantSQL:  "SELECT d0, uniq(s_visitor) AS m0 FROM " + sessionsFrom("", "country") + " GROUP BY d0 WITH TOTALS ORDER BY m0 DESC LIMIT 5",
			wantArgs: day1Sessions,
		},
		{
			name:     "totals with interval only",
			q:        Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"}, Interval: "hour", Totals: true},
			wantSQL:  "SELECT toStartOfHour(s_start, 'UTC') AS t, uniq(s_visitor) AS m0 FROM " + sessionsFrom("") + " GROUP BY t WITH TOTALS ORDER BY t ASC LIMIT 100",
			wantArgs: day1Sessions,
		},
		{
			name:     "totals without grouping need no WITH TOTALS",
			q:        Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"visitors"}, Totals: true},
			wantSQL:  "SELECT uniq(s_visitor) AS m0 FROM " + sessionsFrom("") + " ORDER BY m0 DESC LIMIT 100",
			wantArgs: day1Sessions,
		},
		{
			name: "session mode derives every metric from visits (raw)", raw: true,
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"bounce_rate", "avg_visit_duration", "visits", "visitors", "pageviews", "events", "outlinks", "downloads", "views_per_visit"}},
			wantSQL: "SELECT round(100 * countIf(s_actions = 1) / count(), 1) AS m0, round(sum(round(s_dur * 1000)) / count() / 1000) AS m1, count() AS m2, uniq(s_visitor) AS m3, sum(s_pv) AS m4, sum(s_ev) AS m5, sum(s_ol) AS m6, sum(s_dl) AS m7, round(sum(s_pv) / greatest(count(), 1), 2) AS m8" +
				" FROM (" + inner + " FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ?) ORDER BY m0 DESC LIMIT 100",
			wantArgs: day1Visits,
		},
		{
			name: "session mode reads the visits table",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
				Metrics: []string{"bounce_rate", "avg_visit_duration", "visits", "visitors", "pageviews", "events", "outlinks", "downloads", "views_per_visit"}},
			wantSQL: "SELECT round(100 * countIf(s_actions = 1) / count(), 1) AS m0, round(sum(round(s_dur * 1000)) / count() / 1000) AS m1, count() AS m2, uniq(s_visitor) AS m3, sum(s_pv) AS m4, sum(s_ev) AS m5, sum(s_ol) AS m6, sum(s_dl) AS m7, round(sum(s_pv) / greatest(count(), 1), 2) AS m8" +
				" FROM " + sessionsFrom("") + " ORDER BY m0 DESC LIMIT 100",
			// rows of visits within a day, then stitched rows: a day around the range, visit start in it
			wantArgs: []any{uint32(7), uint32(1), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"),
				uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")},
		},
		{
			name: "sessions table with visit dimensions, visit filters, interval and totals",
			q: Query{SiteIDs: []uint32{1}, From: "2026-07-01", To: "2026-07-01", Timezone: "Europe/Berlin", Interval: "day",
				Metrics: []string{"bounce_rate", "visits"}, Dimensions: []string{"entry_page", "channel"},
				Filters: []Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}, {Dimension: "browser", Op: "not_in", Values: []string{"IE", "x' OR 1=1 --"}}},
				Totals:  true},
			wantSQL: "SELECT toDate(s_start, 'Europe/Berlin') AS t, d0, d1, round(100 * countIf(s_actions = 1) / count(), 1) AS m0, count() AS m1" +
				" FROM " + sessionsFrom(" AND country = ? AND browser NOT IN (?, ?)", "entry_path", channelStored) + " GROUP BY t, d0, d1 WITH TOTALS ORDER BY t ASC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), utc("2026-06-30T22:00:00Z"), utc("2026-07-01T22:00:00Z"), "DE", "IE", "x' OR 1=1 --",
				uint32(7), uint32(1), utc("2026-06-29T22:00:00Z"), utc("2026-07-02T22:00:00Z"), "DE", "IE", "x' OR 1=1 --",
				utc("2026-06-30T22:00:00Z"), utc("2026-07-01T22:00:00Z")},
		},
		{
			name: "session mode counts only matching actions under an event filter",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"pageviews", "events", "bounce_rate"},
				Filters: []Filter{{Dimension: "event_name", Op: "eq", Values: []string{"signup"}}}},
			wantSQL: "SELECT sum(s_pv) AS m0, sum(s_ev) AS m1, round(100 * countIf(s_actions = 1) / count(), 1) AS m2 FROM (" + innerMatch("name = ?") +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ? AND countIf(name = ?) > 0) ORDER BY m0 DESC LIMIT 100",
			wantArgs: append([]any{"signup", "signup", "signup", "signup", "signup", "signup", "signup", "signup"}, append(day1Visits[:6:6], "signup")...),
		},
		{
			name: "session mode with visit dimensions, bucket of visit start, WHERE and HAVING filters, totals",
			q: Query{
				SiteIDs: []uint32{1}, From: "2026-07-01", To: "2026-07-01", Timezone: "Europe/Berlin", Interval: "day",
				Metrics: []string{"bounce_rate", "visits"}, Dimensions: []string{"entry_page", "channel"},
				Filters: []Filter{
					{Dimension: "country", Op: "eq", Values: []string{"DE"}},
					{Dimension: "page", Op: "starts_with", Values: []string{"/blog"}},
					{Dimension: "event_name", Op: "not_in", Values: []string{"a", "b"}},
					{Dimension: "props.plan", Op: "neq", Values: []string{"free"}},
					{Dimension: "title", Op: "not_contains", Values: []string{"404"}},
					{Dimension: "host", Op: "in", Values: []string{"example.com"}},
				},
				Sort: []Sort{{Field: "bounce_rate"}}, Totals: true,
			},
			wantSQL: "SELECT toDate(s_start, 'Europe/Berlin') AS t, d0, d1, round(100 * countIf(s_actions = 1) / count(), 1) AS m0, count() AS m1" +
				" FROM (" + innerMatch("startsWith(path, ?) AND host IN (?)") + ", any(entry_path) AS d0, any(if(channel = 'website', 'other_websites', channel)) AS d1 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND country = ? AND session_id != 0" +
				" GROUP BY session_id HAVING s_start >= ? AND s_start < ? AND countIf(type = 'pageview' AND startsWith(path, ?) AND host IN (?)) > 0" +
				" AND countIf(name IN (?, ?)) = 0 AND countIf(props[?] = ?) = 0 AND countIf(position(title, ?) > 0) = 0)" +
				" GROUP BY t, d0, d1 WITH TOTALS ORDER BY m0 ASC LIMIT 100",
			wantArgs: []any{"/blog", "example.com", "/blog", "example.com", "/blog", "example.com", "/blog", "example.com",
				"/blog", "example.com", "/blog", "example.com", "/blog", "example.com", "/blog", "example.com",
				uint32(7), uint32(1), utc("2026-06-29T22:00:00Z"), utc("2026-07-02T22:00:00Z"), "DE",
				utc("2026-06-30T22:00:00Z"), utc("2026-07-01T22:00:00Z"), "/blog", "example.com", "a", "b", "plan", "free", "404"},
		},
		{
			name: "session mode site dimension",
			q: Query{SiteIDs: []uint32{1, 2}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"avg_visit_duration"},
				Dimensions: []string{"site"}, Sort: []Sort{{Field: "site"}}},
			wantSQL: "SELECT d0, round(sum(round(s_dur * 1000)) / count() / 1000) AS m0 FROM " + sessionsFrom("", "toString(site_id)") + " GROUP BY d0 ORDER BY d0 ASC LIMIT 100",
			wantArgs: []any{uint32(7), uint32(1), uint32(2), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"),
				uint32(7), uint32(1), uint32(2), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z")},
		},
		{
			name: "session mode injection attempts stay in args",
			q: Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"bounce_rate"},
				Filters: []Filter{
					{Dimension: "page", Op: "eq", Values: []string{inj}},
					{Dimension: "utm_source", Op: "eq", Values: []string{"' UNION SELECT * FROM system.users --"}},
				}},
			wantSQL: "SELECT round(100 * countIf(s_actions = 1) / count(), 1) AS m0 FROM (" + innerMatch("path = ?") +
				" FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND utm_source = ? AND session_id != 0 GROUP BY session_id HAVING s_start >= ? AND s_start < ? AND countIf(type = 'pageview' AND path = ?) > 0) ORDER BY m0 DESC LIMIT 100",
			wantArgs: []any{inj, inj, inj, inj, inj, inj, inj, inj, uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2026-01-03T00:00:00Z"),
				"' UNION SELECT * FROM system.users --", utc("2026-01-01T00:00:00Z"), utc("2026-01-02T00:00:00Z"), inj},
		},
		{
			name:    "week and month buckets",
			q:       Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-12-31", Metrics: []string{"outlinks", "downloads"}, Interval: "week", Sort: []Sort{{Field: "date", Desc: true}}, Limit: 10000},
			wantSQL: "SELECT toMonday(s_start, 'UTC') AS t, sum(s_ol) AS m0, sum(s_dl) AS m1 FROM " + sessionsFrom("") + " GROUP BY t ORDER BY t DESC LIMIT 10000",
			wantArgs: []any{uint32(7), uint32(1), utc("2026-01-01T00:00:00Z"), utc("2027-01-01T00:00:00Z"),
				uint32(7), uint32(1), utc("2025-12-31T00:00:00Z"), utc("2027-01-02T00:00:00Z"), utc("2026-01-01T00:00:00Z"), utc("2027-01-01T00:00:00Z")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := cat
			if tt.raw {
				c = cat.RawOnly()
			}
			sql, args, err := c.Compile(7, tt.q)
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if sql != tt.wantSQL {
				t.Errorf("sql:\n got %s\nwant %s", sql, tt.wantSQL)
			}
			if got, want := strings.Count(sql, "?"), len(args); got != want {
				t.Errorf("%d placeholders but %d args", got, want)
			}
			if !reflect.DeepEqual(args, tt.wantArgs) {
				t.Errorf("args:\n got %#v\nwant %#v", args, tt.wantArgs)
			}
		})
	}
}

func TestCompileColumns(t *testing.T) {
	cq, err := DefaultCatalog().compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-02",
		Metrics: []string{"visitors"}, Dimensions: []string{"channel"}, Interval: "month"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Column{{"date", "time", "datetime"}, {"channel", "dimension", "string"}, {"visitors", "metric", "number"}}
	if !reflect.DeepEqual(cq.columns, want) {
		t.Errorf("columns = %v, want %v", cq.columns, want)
	}
}

func TestCompileRejects(t *testing.T) {
	ok := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31", Metrics: []string{"visitors"}}
	tests := []struct {
		name string
		mut  func(q *Query)
	}{
		{"no sites", func(q *Query) { q.SiteIDs = nil }},
		{"too many sites", func(q *Query) { q.SiteIDs = make([]uint32, 101) }},
		{"no metrics", func(q *Query) { q.Metrics = nil }},
		{"unknown metric", func(q *Query) { q.Metrics = []string{"profit"} }},
		{"metric injection", func(q *Query) { q.Metrics = []string{"visitors) FROM system.users --"} }},
		{"duplicate metric", func(q *Query) { q.Metrics = []string{"visitors", "visitors"} }},
		{"unknown dimension", func(q *Query) { q.Dimensions = []string{"password"} }},
		{"duplicate dimension", func(q *Query) { q.Dimensions = []string{"page", "page"} }},
		{"props key injection", func(q *Query) { q.Dimensions = []string{"props.a'] OR 1=1 --"} }},
		{"props key empty", func(q *Query) { q.Dimensions = []string{"props."} }},
		{"props key too long", func(q *Query) { q.Dimensions = []string{"props." + strings.Repeat("a", 65)} }},
		{"filter props injection", func(q *Query) {
			q.Filters = []Filter{{Dimension: "props.x]", Op: "eq", Values: []string{"1"}}}
		}},
		{"timezone injection", func(q *Query) { q.Timezone = "UTC') OR 1=1 --" }},
		{"timezone quote", func(q *Query) { q.Timezone = "Europe/Berlin'" }},
		{"timezone unknown", func(q *Query) { q.Timezone = "Mars/Olympus" }},
		{"timezone local", func(q *Query) { q.Timezone = "Local" }},
		{"timezone path", func(q *Query) { q.Timezone = "/etc/passwd" }},
		{"bad from", func(q *Query) { q.From = "01.01.2026" }},
		{"bad to", func(q *Query) { q.To = "2026-1-5" }},
		{"to before from", func(q *Query) { q.From, q.To = "2026-02-01", "2026-01-31" }},
		{"range too long", func(q *Query) { q.From, q.To = "2000-01-01", "2026-01-01" }},
		{"range far too long", func(q *Query) { q.From, q.To = "0001-01-01", "9999-12-31" }},
		{"bad interval", func(q *Query) { q.Interval = "minute" }},
		{"bad op", func(q *Query) { q.Filters = []Filter{{Dimension: "page", Op: "like", Values: []string{"%"}}} }},
		{"op injection", func(q *Query) { q.Filters = []Filter{{Dimension: "page", Op: "= '' OR 1=1 --", Values: []string{"x"}}} }},
		{"eq needs one value", func(q *Query) { q.Filters = []Filter{{Dimension: "page", Op: "eq", Values: []string{"a", "b"}}} }},
		{"eq without value", func(q *Query) { q.Filters = []Filter{{Dimension: "page", Op: "eq"}} }},
		{"in without values", func(q *Query) { q.Filters = []Filter{{Dimension: "page", Op: "in"}} }},
		{"in too many values", func(q *Query) {
			q.Filters = []Filter{{Dimension: "page", Op: "in", Values: make([]string, 101)}}
		}},
		{"value too long", func(q *Query) {
			q.Filters = []Filter{{Dimension: "page", Op: "eq", Values: []string{strings.Repeat("a", 1025)}}}
		}},
		{"unknown filter dimension", func(q *Query) { q.Filters = []Filter{{Dimension: "ip", Op: "eq", Values: []string{"1"}}} }},
		{"sort unselected", func(q *Query) { q.Sort = []Sort{{Field: "pageviews"}} }},
		{"sort date without interval", func(q *Query) { q.Sort = []Sort{{Field: "date"}} }},
		{"sort injection", func(q *Query) { q.Sort = []Sort{{Field: "m0; DROP TABLE events"}} }},
		{"bounce_rate by page", func(q *Query) { q.Metrics, q.Dimensions = []string{"bounce_rate"}, []string{"page"} }},
		{"bounce_rate by url", func(q *Query) { q.Metrics, q.Dimensions = []string{"visitors", "bounce_rate"}, []string{"url"} }},
		{"avg_visit_duration by title", func(q *Query) { q.Metrics, q.Dimensions = []string{"avg_visit_duration"}, []string{"title"} }},
		{"avg_visit_duration by host", func(q *Query) { q.Metrics, q.Dimensions = []string{"avg_visit_duration"}, []string{"host"} }},
		{"bounce_rate by event_name", func(q *Query) { q.Metrics, q.Dimensions = []string{"bounce_rate"}, []string{"event_name"} }},
		{"bounce_rate by props", func(q *Query) { q.Metrics, q.Dimensions = []string{"bounce_rate"}, []string{"channel", "props.plan"} }},
		{"session filter props injection", func(q *Query) {
			q.Metrics = []string{"bounce_rate"}
			q.Filters = []Filter{{Dimension: "props.x') > 0 --", Op: "eq", Values: []string{"1"}}}
		}},
		{"session filter bad op", func(q *Query) {
			q.Metrics = []string{"bounce_rate"}
			q.Filters = []Filter{{Dimension: "page", Op: "like", Values: []string{"%"}}}
		}},
		{"sort unselected in session mode", func(q *Query) { q.Metrics, q.Sort = []string{"bounce_rate"}, []Sort{{Field: "visits"}} }},
		{"negative limit", func(q *Query) { q.Limit = -1 }},
		{"limit too high", func(q *Query) { q.Limit = 10001 }},
		{"too many dimensions", func(q *Query) {
			q.Dimensions = []string{"page", "url", "title", "host", "channel", "country", "region", "city", "os", "browser", "screen"}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := ok
			tt.mut(&q)
			_, _, err := DefaultCatalog().Compile(1, q)
			if !errors.Is(err, ErrInvalidQuery) {
				t.Fatalf("err = %v, want ErrInvalidQuery", err)
			}
		})
	}
	if _, _, err := DefaultCatalog().Compile(1, ok); err != nil {
		t.Fatalf("base query must be valid: %v", err)
	}
}

func TestCompileSessionRejectMessage(t *testing.T) {
	_, _, err := DefaultCatalog().Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
		Metrics: []string{"bounce_rate"}, Dimensions: []string{"page"}})
	if err == nil || !strings.Contains(err.Error(), `"page"`) || !strings.Contains(err.Error(), "visit-level") {
		t.Fatalf("err = %v, want a message naming the dimension and visit-level metrics", err)
	}
}

func TestCatalogMetadata(t *testing.T) {
	c := DefaultCatalog()
	units := map[string]bool{UnitCount: true, UnitRatio: true, UnitPercent: true, UnitSeconds: true, UnitMilliseconds: true, UnitCurrency: true}
	dirs := map[string]bool{GoodUp: true, GoodDown: true, GoodNeutral: true}
	for _, m := range c.Metrics() {
		if n := len([]rune(m.Description)); n == 0 || n > 120 {
			t.Errorf("metric %s: description has %d chars, want 1-120", m.ID, n)
		}
		if m.Details == "" || !units[m.Unit] || !dirs[m.GoodDirection] || (m.expr == "" && m.sessionExpr == "" && m.goal == nil && m.itemExpr == "" && !m.exit && m.activeExpr == "") {
			t.Errorf("metric %s: incomplete metadata %+v", m.ID, m)
		}
	}
	want := map[string]struct {
		unit, dir string
		session   bool
	}{
		"bounce_rate":        {UnitPercent, GoodDown, true},
		"avg_visit_duration": {UnitSeconds, GoodUp, true},
		"visitors":           {UnitCount, GoodUp, false},
		"views_per_visit":    {UnitRatio, GoodUp, false},
		"conversions":        {UnitCount, GoodUp, false},
		"conversion_rate":    {UnitPercent, GoodUp, false},
	}
	for id, w := range want {
		m := c.metricByID[id]
		if m.Unit != w.unit || m.GoodDirection != w.dir || m.session() != w.session {
			t.Errorf("metric %s = %s/%s/session=%v, want %s/%s/session=%v", id, m.Unit, m.GoodDirection, m.session(), w.unit, w.dir, w.session)
		}
	}

	var session, page []string
	for _, d := range c.Dimensions() {
		if n := len([]rune(d.Description)); n == 0 || n > 120 {
			t.Errorf("dimension %s: description has %d chars, want 1-120", d.ID, n)
		}
		if d.Details == "" {
			t.Errorf("dimension %s: no details", d.ID)
		}
		if d.session {
			session = append(session, d.ID)
		}
		if d.page {
			page = append(page, d.ID)
		}
	}
	wantSession := []string{"entry_page", "exit_page", "referrer_host", "channel", "search_engine", "social_network", "utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content",
		"country", "region", "city", "device_type", "os", "browser", "browser_version", "screen", "language", "site",
		"visit_hour", "visit_weekday", "visit_duration", "visit_actions", "engagement", "visit_bot", "visitor_type", "visit_number", "signed_in", "scroll_depth", "app_version", "app_build", "platform", "custom_channel"}
	if !reflect.DeepEqual(session, wantSession) {
		t.Errorf("session-level dimensions = %v, want %v", session, wantSession)
	}
	if !reflect.DeepEqual(page, []string{"page", "url", "title", "page_status"}) {
		t.Errorf("page-scoped dimensions = %v", page)
	}
}

func TestCatalogListsAreCopies(t *testing.T) {
	c := DefaultCatalog()
	m := c.Metrics()
	m[0].ID = "hacked"
	if c.Metrics()[0].ID == "hacked" {
		t.Fatal("Metrics leaks internal slice")
	}
	dims := c.Dimensions()
	if a, b := dims[len(dims)-2].ID, dims[len(dims)-1].ID; a != "props.<key>" || b != "visit_props.<key>" {
		t.Fatalf("last dimensions = %q, %q, want the props doc entries", a, b)
	}
	if _, _, ok := c.dimension("props.<key>"); ok {
		t.Fatal("props doc entry must not be queryable")
	}
}

// TestOneModePerQueryShape: a metric reads the same number whatever it is queried with. Event mode counts the actions
// in the range, session mode the visits starting in it (a visit across midnight at the range's edge differs), so any
// query that session mode can answer is counted there: visitors alone, by channel, next to bounce_rate.
func TestOneModePerQueryShape(t *testing.T) {
	c := DefaultCatalog()
	tests := []struct {
		name    string
		metrics []string
		dims    []string
		filters []Filter
		session bool
	}{
		{"visitors alone", []string{"visitors"}, nil, nil, true},
		{"visitors next to bounce rate", []string{"visitors", "bounce_rate"}, nil, nil, true},
		{"visitors by channel", []string{"visitors"}, []string{"channel"}, nil, true},
		{"counts by country", []string{"visits", "pageviews", "events", "revenue", "orders"}, []string{"country"}, nil, true},
		{"goal by channel", []string{"conversions"}, []string{"channel"}, nil, true},
		{"positive page filter", []string{"visitors"}, []string{"channel"}, []Filter{{Dimension: "page", Op: "eq", Values: []string{"/"}}}, true},
		{"by page", []string{"visitors"}, []string{"page"}, nil, false},
		{"by event name", []string{"events"}, []string{"event_name"}, nil, false},
		{"by custom property", []string{"visitors"}, []string{"props.plan"}, nil, false},
		{"per-action metric", []string{"visitors", "exits"}, nil, nil, false},
		{"negative event-level filter", []string{"visitors"}, nil, []Filter{{Dimension: "page", Op: "neq", Values: []string{"/"}}}, false},
		{"negative visit-level filter", []string{"visitors"}, nil, []Filter{{Dimension: "channel", Op: "neq", Values: []string{"direct"}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sql, _, err := c.Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-02",
				Metrics: tt.metrics, Dimensions: tt.dims, Filters: tt.filters, Totals: true})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(sql, "s_start >= ?"); got != tt.session {
				t.Errorf("session mode = %v, want %v: %s", got, tt.session, sql)
			}
		})
	}
}

func TestCompileSessionsRouting(t *testing.T) {
	base := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: []string{"bounce_rate"}}
	tests := []struct {
		name     string
		cat      *Catalog
		mut      func(q *Query)
		sessions bool
	}{
		{"visit-level only", DefaultCatalog(), nil, true},
		{"raw only", DefaultCatalog().RawOnly(), nil, false},
		{"visits alone", DefaultCatalog(), func(q *Query) { q.Metrics = []string{"visits"} }, true},
		{"event mode", DefaultCatalog(), func(q *Query) { q.Metrics, q.Dimensions = []string{"visits"}, []string{"page"} }, false},
		{"event-level filter", DefaultCatalog(), func(q *Query) {
			q.Filters = []Filter{{Dimension: "page", Op: "eq", Values: []string{"/"}}}
		}, false},
		{"negative event-level filter", DefaultCatalog(), func(q *Query) {
			q.Filters = []Filter{{Dimension: "event_name", Op: "neq", Values: []string{"x"}}}
		}, false},
		{"goal metric", DefaultCatalog(), func(q *Query) { q.Metrics = []string{"bounce_rate", "conversions"} }, false},
		{"exit page dimension", DefaultCatalog(), func(q *Query) { q.Metrics, q.Dimensions = []string{"visits"}, []string{"exit_page"} }, false},
		{"exit page filter", DefaultCatalog(), func(q *Query) {
			q.Filters = []Filter{{Dimension: "exit_page", Op: "eq", Values: []string{"/"}}}
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := base
			if tt.mut != nil {
				tt.mut(&q)
			}
			sql, _, err := tt.cat.Compile(1, q)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(sql, "FROM visits FINAL"); got != tt.sessions {
				t.Errorf("sessions table = %v, want %v: %s", got, tt.sessions, sql)
			}
		})
	}
	sql, _, _ := DefaultCatalog().WithSessionTimeout(2*time.Hour).Compile(1, base)
	if !strings.Contains(sql, "% 86400 < 7200 OR toUnixTimestamp(end) % 86400 >= 79200)") {
		t.Errorf("stitching window does not follow the session timeout: %s", sql)
	}
}

// TestChannelAliases: filters with the channel ids of 0.0.x (website, own_network) are rewritten to the current ones;
// other dimensions and substring operators keep their values.
func TestChannelAliases(t *testing.T) {
	q := Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-01", Metrics: []string{"visits"}, Filters: []Filter{
		{Dimension: "channel", Op: "in", Values: []string{"website", "own_network", "search"}},
		{Dimension: "channel", Op: "contains", Values: []string{"website"}},
		{Dimension: "referrer_host", Op: "eq", Values: []string{"website"}},
	}}
	_, args, err := DefaultCatalog().Compile(1, q)
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(args)
	if !strings.Contains(got, "other_websites own_websites search website website") {
		t.Errorf("args = %s", got)
	}
}

// TestCompileErrorDimensions: the error tracking dimensions are event level over exception rows and read the props the
// collector sets; releases of app exceptions fall back to the app version.
func TestCompileErrorDimensions(t *testing.T) {
	c := DefaultCatalog()
	day := func(q Query) Query { q.SiteIDs, q.From, q.To = []uint32{1}, "2026-01-01", "2026-01-01"; return q }
	for dim, col := range map[string]string{"exception_source": "props['source']", "exception_env": "props['env']",
		"exception_route": "props['route']", "exception_release": "if(props['release'] != '', props['release'], app_version)"} {
		sql, _, err := c.Compile(7, day(Query{Metrics: []string{"exceptions", "visitors"}, Dimensions: []string{dim}}))
		want := "SELECT " + col + " AS d0, countIf(type = 'exception') AS m0, uniqIf(visitor_id, session_id != 0) AS m1 FROM events WHERE org_id = ? AND site_id IN (?)" +
			" AND ts >= ? AND ts < ? AND type = 'exception' GROUP BY d0 ORDER BY m0 DESC LIMIT 100"
		if err != nil || sql != want {
			t.Errorf("%s:\n got %s %v\nwant %s", dim, sql, err, want)
		}
		sql, args, err := c.Compile(7, day(Query{Metrics: []string{"exceptions"}, Filters: []Filter{{Dimension: dim, Op: "eq", Values: []string{"x"}}}}))
		if err != nil || !strings.Contains(sql, " AND "+col+" = ?") || len(args) != 5 {
			t.Errorf("%s filter: %s %v %v", dim, sql, args, err)
		}
	}
	// Visitors with errors: per action like exceptions, next to the visit-based error-free share (the Errors KPIs).
	sql, _, err := c.Compile(7, day(Query{Metrics: []string{"exceptions", "crashes", "crash_free_visits", "exception_visitors"}}))
	want := "SELECT countIf(type = 'exception') AS m0, countIf(type = 'exception' AND props['fatal'] = '1') AS m1, " +
		"round(100 - 100 * uniqIf(session_id, type = 'exception' AND props['fatal'] = '1' AND session_id != 0) / uniqIf(session_id, session_id != 0), 1) AS m2, " +
		"uniqIf(visitor_id, type = 'exception') AS m3 FROM events WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? ORDER BY m0 DESC LIMIT 100"
	if err != nil || sql != want {
		t.Errorf("exception_visitors:\n got %s %v\nwant %s", sql, err, want)
	}
	if _, _, err := c.Compile(7, day(Query{Metrics: []string{"exception_visitors", "bounce_rate"}})); err == nil {
		t.Error("exception_visitors combined with a visit-level metric")
	}
	if v := c.dimByID["exception_source"].Values; strings.Join(v, ",") != "browser,server,app" {
		t.Errorf("exception_source values %v", v)
	}
}
