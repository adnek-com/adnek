package semantic

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/adnek-com/adnek/internal/sites"
)

// Daily rollups (ClickHouse migrations 00009 and 00010).
//
// rollup_days holds per site, UTC day and dimension value the session-mode aggregates of the visits starting that day
// (count, bounces, duration, action counts, uniq state of visitors): every query the rollup can serve is counted in
// session mode (perVisit, query.go). Rows of kind "e" (event mode, written until 2026-12) are no longer read or
// written; retention removes them. RollupJob computes a closed day with the same aggregates the live path uses and records the
// day's change token (event_days). A query takes a day from the rollup only while that token is current and reads
// everything else live (today, late, duplicated or deleted data, the edges of a non-UTC range), then merges both:
// uniq states merge to exactly the value of one pass over the same rows, counts and sums add up. So a query returns
// the same rows with or without the rollup (rollup_integration_test.go).
//
// Served: queries without filters, with at most one dimension of rollupDims (or site), metrics of
// rollupMetrics, any timezone without interval, day/week/month buckets in UTC. Sites outside UTC (UseSiteZones) also
// get their local days, stored as kind@zone, which serve day/week/month buckets in that zone (refreshZoneRollups).
// Everything else compiles as before.

const (
	rollupSession = "s" // the stored kind of every rollup day (kind@zone for local days)
	// rollupEvent: tokenDays of a day itself, without its neighbours (no rollup kind since 2026-12).
	rollupEvent = "e"
	// rollupDelay: a day is computed this long after its token can stop changing (ingest lag), so most days are
	// computed once.
	rollupDelay = 15 * time.Minute
	// rollupMaxRanges caps the live ranges of one query; more (scattered stale days) reads everything live.
	rollupMaxRanges = 8
	rollupBatch     = 200  // stale days fetched per round of a job pass
	rollupPassMax   = 5000 // days computed per pass at most; the next pass continues
	oneDay          = 24 * time.Hour
)

// rollupDims are the dimensions rollup_days holds, one statement each, plus the empty dim for all rows. Rows hold one
// uniq state and the visit counts, which most reports read without the state (bounce rate, duration by channel:
// 1.5 s → 0.04 s at 100M events).
// ponytail: fixed list; add a dimension (and a test case) only with a measurement that it beats the live path.
var rollupDims = []string{"channel", "country", "device_type", "os", "browser", "entry_page", "referrer_host", "utm_source", "utm_medium", "utm_campaign"}

// rollupMetrics are the outer aggregates over rollupCols; each equals the metric's live sessionExpr on the same rows,
// including its result type.
var rollupMetrics = map[string]string{
	"visitors": "uniqMerge(r_visitors)", "visits": "sum(r_n)", "pageviews": "sum(r_pv)",
	"events": "sum(r_ev)", "outlinks": "sum(r_ol)", "downloads": "sum(r_dl)",
	"views_per_visit":    "round(sum(r_pv) / greatest(sum(r_n), 1), 2)",
	"bounce_rate":        "round(100 * sum(r_bounces) / sum(r_n), 1)",
	"avg_visit_duration": "round(sum(r_dur) / sum(r_n) / 1000)",
}

// rollupCols are the stored columns, in the order of rollupAggs.
const rollupCols = "visitors, visit_count, bounces, duration_ms, pageviews, events, outlinks, downloads"

// rollupAggs are the per-day aggregates over the visit rows of sessionsSource, aliased like the outer query reads them.
const rollupAggs = "uniqState(s_visitor) AS r_visitors, count() AS r_n, countIf(s_actions = 1) AS r_bounces," +
	" toInt64(sum(round(s_dur * 1000))) AS r_dur, sum(s_pv) AS r_pv, sum(s_ev) AS r_ev, sum(s_ol) AS r_ol, sum(s_dl) AS r_dl"

// rollupAliases lists the r_* aliases of rollupAggs (the rollup branch reads the stored columns as these).
const rollupAliases = "r_visitors, r_n, r_bounces, r_dur, r_pv, r_ev, r_ol, r_dl"

// rollupPlan is a query the rollup can serve.
type rollupPlan struct {
	dim        string   // dimension id, "" = none; "site" reads the all-rows rows of each site
	column     string   // live SQL column of dim
	metrics    []string // outer metric expressions, in query order
	interval   string
	totals     bool
	start, end time.Time // the query range, UTC
	lo, hi     time.Time // the whole days within it: [lo, hi)
	sites      []uint32
	// zone and loc: local days of a non-UTC zone (stored as kind@zone, computed for the sites in that zone); nil loc =
	// UTC days.
	zone string
	loc  *time.Location
}

// key is the stored kind of the plan's days: rollupSession, or rollupSession@zone for local days.
func (p rollupPlan) key() string { return zoneKind(rollupSession, p.zone) }

func zoneKind(kind, zone string) string {
	if zone == "" {
		return kind
	}
	return kind + "@" + zone
}

// next is the start of the day after the one starting at d (local days last 23 or 25 hours on DST changes).
func (p rollupPlan) next(d time.Time) time.Time { return nextDay(d, p.loc) }

func nextDay(d time.Time, loc *time.Location) time.Time {
	if loc == nil {
		return d.Add(oneDay)
	}
	l := d.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day()+1, 0, 0, 0, 0, loc).UTC()
}

// date is the calendar date of the day starting at d, as rollup_days.day stores it (UTC midnight of that date).
func (p rollupPlan) date(d time.Time) time.Time { return dayDate(d, p.loc) }

func dayDate(d time.Time, loc *time.Location) time.Time {
	if loc == nil {
		return d
	}
	l := d.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

// tokenDays are the UTC days whose event_days tokens cover the day [start, end) of kind: the days it overlaps, and
// in session mode also their neighbours (the live path stitches visits across midnight). In UTC: event mode the day,
// session mode the day and both neighbours.
func tokenDays(kind string, start, end time.Time) []time.Time {
	if kind == rollupSession {
		start, end = start.Add(-oneDay), end.Add(oneDay)
	}
	var out []time.Time
	for d := start.Truncate(oneDay); d.Before(end); d = d.Add(oneDay) {
		out = append(out, d)
	}
	return out
}

// rollupPlan returns the plan for q over UTC days, or false when the rollup cannot serve it (the live path then
// reports any error).
func (c *Catalog) rollupPlan(q Query) (rollupPlan, bool) { return c.rollupPlanIn(q, false) }

// rollupPlanIn is rollupPlan; local: over the local days of q's zone instead (non-UTC zones only), which also serves
// day/week/month buckets there.
func (c *Catalog) rollupPlanIn(q Query, local bool) (rollupPlan, bool) {
	if c.raw || len(q.Filters) > 0 || len(q.Dimensions) > 1 || len(q.Metrics) == 0 {
		return rollupPlan{}, false
	}
	start, end, loc, tz, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil || local && tz == "UTC" {
		return rollupPlan{}, false
	}
	switch q.Interval {
	case "":
	case "day", "week", "month":
		if tz != "UTC" && !local { // buckets of other zones split UTC days
			return rollupPlan{}, false
		}
	default:
		return rollupPlan{}, false
	}
	// Every metric and dimension below has a per-visit form: the live path counts these queries in session mode too
	// (perVisit, query.go).
	p := rollupPlan{interval: q.Interval, totals: q.Totals, start: start, end: end, sites: q.SiteIDs}
	for i, id := range q.Metrics {
		expr, ok := rollupMetrics[id]
		if !ok || slices.Contains(q.Metrics[:i], id) {
			return rollupPlan{}, false
		}
		p.metrics = append(p.metrics, expr)
	}
	if len(q.Dimensions) == 1 {
		p.dim = q.Dimensions[0]
		d, _, ok := c.dimension(p.dim) // the query's catalog: channel may be network-aware (network.go)
		if !ok || p.dim != "site" && !slices.Contains(rollupDims, p.dim) {
			return rollupPlan{}, false
		}
		p.column = d.column
	}
	if local { // the range is whole local days
		p.zone, p.loc, p.lo, p.hi = tz, loc, start, end
		return p, true
	}
	p.lo, p.hi = start.Truncate(oneDay), end.Truncate(oneDay)
	if p.lo.Before(start) {
		p.lo = p.lo.Add(oneDay)
	}
	if !p.lo.Before(p.hi) {
		return rollupPlan{}, false
	}
	return p, true
}

// rollup compiles q against the rollup if it can serve it and at least one of its days is computed and current;
// else nil. raw is q compiled for the live path: its columns and ORDER BY/LIMIT tail are reused. A failing lookup
// also returns nil: reports never depend on the rollup.
func (e *Engine) rollup(ctx context.Context, cat *Catalog, orgID uint32, q Query, raw *compiled) *compiled {
	// Local days of the query's zone first (sites in that zone, RefreshRollups), else whole UTC days.
	p, served, ok := e.rollupServed(ctx, cat, orgID, q, true)
	if !ok {
		p, served, ok = e.rollupServed(ctx, cat, orgID, q, false)
	}
	if !ok {
		return nil
	}
	live := liveRanges(p.start, p.end, served, p.next)
	if len(live) > rollupMaxRanges {
		return nil
	}
	tail := strings.LastIndex(raw.sql, " ORDER BY ")
	if tail < 0 {
		return nil
	}
	sql, args := cat.rollupSQL(orgID, p, served, live)
	cq := *raw
	cq.sql, cq.args = sql+raw.sql[tail:], args
	return &cq
}

// rollupServed plans q (local: over the zone's local days) and returns the plan with its served days, or false when
// the rollup cannot serve it. Local days must hit at least one computed day, else the UTC plan is tried.
func (e *Engine) rollupServed(ctx context.Context, cat *Catalog, orgID uint32, q Query, local bool) (rollupPlan, []servedDay, bool) {
	p, ok := cat.rollupPlanIn(q, local)
	// The job computes with the base catalog: a per-org column (network.go maps channel to own_websites) is not stored.
	if base := e.cat.dimByID[p.dim]; !ok || p.dim != "" && base.column != p.column {
		return p, nil, false
	}
	served, hits, err := e.servedDays(ctx, orgID, p)
	if err != nil || len(served) == 0 || local && hits == 0 {
		return p, nil, false
	}
	return p, served, true
}

// servedDay is a day the rollup serves: its start (UTC instant) and, for local days, the (site, generation) pairs to
// read (sites without events that day have none).
type servedDay struct {
	start time.Time
	gens  [][2]uint64
}

// rollupSQL builds the query without its ORDER BY/LIMIT tail: the outer aggregates over the rollup rows of the served
// days and the live aggregates of the remaining ranges.
func (c *Catalog) rollupSQL(orgID uint32, p rollupPlan, served []servedDay, live [][2]time.Time) (string, []any) {
	sites := placeholders(len(p.sites))
	siteArgs := func() []any {
		a := []any{orgID}
		for _, s := range p.sites {
			a = append(a, s)
		}
		return a
	}
	dim, stored := p.dim, "value"
	switch p.dim {
	case "":
		stored = "''"
	case "site":
		dim, stored = "", "toString(site_id)"
	}

	// The rollup rows of the served days: the generation of the day's latest state, for days that still have events
	// (a deleted site's rows are never read, even if a job run raced the delete).
	dates := make([]time.Time, len(served))
	for i, d := range served {
		dates[i] = p.date(d.start)
	}
	var dayConds []string
	var dayArgs []any
	for _, r := range dayRanges(dates) {
		dayConds = append(dayConds, "(day >= ? AND day < ?)")
		dayArgs = append(dayArgs, r[0], r[1])
	}
	days := "(" + strings.Join(dayConds, " OR ") + ")"
	scope := "org_id = ? AND site_id IN (" + sites + ")"
	branches := []string{"SELECT day AS r_day, " + stored + " AS r_value, " + rollupAliasedCols() +
		" FROM rollup_days WHERE " + scope + " AND kind = ? AND dim = ? AND " + days +
		" AND (site_id, day, gen) IN (SELECT site_id, day, max(gen) FROM rollup_state WHERE " + scope + " AND kind = ? AND " + days + " GROUP BY site_id, day)" +
		" AND (site_id, day) IN (SELECT site_id, day FROM event_days WHERE " + scope + " AND " + days + ")"}
	args := slices.Concat(siteArgs(), []any{p.key(), dim}, dayArgs, siteArgs(), []any{p.key()}, dayArgs, siteArgs(), dayArgs)
	dayOf := func(col string) string { return "toDate(" + col + ")" }
	if p.loc != nil {
		// Local days: exactly the generations servedDays matched (site ids, dates and generations are numbers, inlined).
		var pins []string
		for i, d := range served {
			for _, g := range d.gens {
				pins = append(pins, fmt.Sprintf("(%d, toDate('%s'), %d)", g[0], dates[i].Format(dateLayout), g[1]))
			}
		}
		branches = []string{"SELECT day AS r_day, " + stored + " AS r_value, " + rollupAliasedCols() +
			" FROM rollup_days WHERE " + scope + " AND kind = ? AND dim = ? AND " + days + " AND (site_id, day, gen) IN (" + strings.Join(pins, ", ") + ")"}
		args = slices.Concat(siteArgs(), []any{p.key(), dim}, dayArgs)
		dayOf = func(col string) string { return "toDate(" + col + ", '" + p.zone + "')" } // a zone of parsePeriod: safe literal
	}

	for _, r := range live {
		var cols []string
		value := "''"
		if p.dim != "" {
			cols, value = []string{p.column}, "toString(d0)"
			if p.dim == "site" {
				cols = []string{"toString(site_id)"}
			}
		}
		src, srcArgs := c.sessionsSource(orgID, p.sites, r[0], r[1], cols, nil, nil)
		branches = append(branches, "SELECT "+dayOf("s_start")+" AS r_day, "+value+" AS r_value, "+rollupAggs+
			" FROM "+src+" GROUP BY r_day, r_value")
		args = append(args, srcArgs...)
	}

	var sel, group []string
	if p.interval != "" {
		bucket := map[string]string{"day": "r_day", "week": "toMonday(r_day)", "month": "toStartOfMonth(r_day)"}[p.interval]
		sel, group = append(sel, bucket+" AS t"), append(group, "t")
	}
	if p.dim != "" {
		sel, group = append(sel, "r_value AS d0"), append(group, "d0")
	}
	for i, m := range p.metrics {
		sel = append(sel, m+" AS m"+strconv.Itoa(i))
	}
	sql := "SELECT " + strings.Join(sel, ", ") + " FROM (" + strings.Join(branches, " UNION ALL ") + ")"
	if len(group) > 0 {
		sql += " GROUP BY " + strings.Join(group, ", ")
		if p.totals {
			sql += " WITH TOTALS"
		}
	}
	return sql, args
}

// rollupAliasedCols reads the stored columns as the aliases of rollupAggs.
func rollupAliasedCols() string {
	cols, aliases := strings.Split(rollupCols, ", "), strings.Split(rollupAliases, ", ")
	out := make([]string, len(cols))
	for i := range cols {
		out[i] = cols[i] + " AS " + aliases[i]
	}
	return strings.Join(out, ", ")
}

// servedDays returns the days of [p.lo, p.hi) the rollup serves for every queried site, and how many (site, day)
// pairs it reads from the rollup: days without events, and days whose latest computed state carries the current
// token (the sum of the event_days tokens of tokenDays).
func (e *Engine) servedDays(ctx context.Context, orgID uint32, p rollupPlan) ([]servedDay, int, error) {
	type key struct {
		site uint32
		day  time.Time
	}
	scope := "org_id = ? AND site_id IN (" + placeholders(len(p.sites)) + ")"
	args := []any{orgID}
	for _, s := range p.sites {
		args = append(args, s)
	}
	read := func(sql string, extra ...any) (map[key][2]uint64, error) {
		rows, err := e.conn.Query(ctx, sql, slices.Concat(args, extra)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[key][2]uint64{}
		for rows.Next() {
			var k key
			var v [2]uint64
			if err := rows.Scan(&k.site, &k.day, &v[0], &v[1]); err != nil {
				return nil, err
			}
			out[key{k.site, k.day.UTC()}] = v
		}
		return out, rows.Err()
	}
	toks, err := read("SELECT site_id, day, sum(n), toUInt64(0) FROM event_days WHERE "+scope+" AND day >= ? AND day <= ? GROUP BY site_id, day",
		p.lo.Truncate(oneDay).Add(-2*oneDay), p.hi.Add(2*oneDay))
	if err != nil {
		return nil, 0, err
	}
	state, err := read("SELECT site_id, day, argMax(tok, gen), max(gen) FROM rollup_state WHERE "+scope+" AND kind = ? AND day >= ? AND day < ? GROUP BY site_id, day",
		p.key(), p.date(p.lo), p.date(p.hi))
	if err != nil {
		return nil, 0, err
	}
	var served []servedDay
	hits := 0
	for d := p.lo; d.Before(p.hi); d = p.next(d) {
		end := p.next(d)
		sum := func(site uint32, kind string) (n uint64) {
			for _, u := range tokenDays(kind, d, end) {
				n += toks[key{site, u}][0]
			}
			return n
		}
		day, ok := servedDay{start: d}, true
		for _, s := range p.sites {
			if sum(s, rollupEvent) == 0 {
				continue // no events that day: nothing to read
			}
			st, has := state[key{s, p.date(d)}]
			if !has || st[0] != sum(s, rollupSession) {
				ok = false
				break
			}
			day.gens = append(day.gens, [2]uint64{uint64(s), st[1]})
		}
		if ok {
			served, hits = append(served, day), hits+len(day.gens)
		}
	}
	return served, hits, nil
}

// liveRanges returns [start, end) without the served days (sorted, whole days within it; next gives a day's end).
func liveRanges(start, end time.Time, served []servedDay, next func(time.Time) time.Time) [][2]time.Time {
	var out [][2]time.Time
	cur := start
	for _, d := range served {
		if d.start.After(cur) {
			out = append(out, [2]time.Time{cur, d.start})
		}
		cur = next(d.start)
	}
	if cur.Before(end) {
		out = append(out, [2]time.Time{cur, end})
	}
	return out
}

// dayRanges merges sorted days into [first, last+1 day) runs.
func dayRanges(days []time.Time) [][2]time.Time {
	var out [][2]time.Time
	for _, d := range days {
		if n := len(out); n > 0 && out[n-1][1].Equal(d) {
			out[n-1][1] = d.Add(oneDay)
			continue
		}
		out = append(out, [2]time.Time{d, d.Add(oneDay)})
	}
	return out
}

// rollupInserts returns the statements that compute one site's day [start, end) as generation gen into rollup_days,
// stored as kind key (rollupSession or rollupSession@zone) and day date. One statement per dimension, not GROUPING
// SETS: over the visits subquery, GROUPING SETS took 50 s and 4 GiB for a day of the 100M-event site (the source
// alone: 0.14 s, 130 MiB; one dimension: 0.2 s, 350 MiB).
func (c *Catalog) rollupInserts(key string, orgID, siteID uint32, date, start, end time.Time, gen uint64) []stmt {
	head := "INSERT INTO rollup_days (org_id, site_id, day, kind, dim, value, gen, " + rollupCols + ") SELECT ?, ?, ?, ?, r_dim, r_val, ?, " +
		rollupAliases + " FROM (SELECT "
	cols := make([]string, len(rollupDims))
	for i, id := range rollupDims {
		cols[i] = c.dimByID[id].column
	}
	src, srcArgs := c.sessionsSource(orgID, []uint32{siteID}, start, end, cols, nil, nil)
	args := slices.Concat([]any{orgID, siteID, date, key, gen}, srcArgs)
	out := []stmt{{head + "'' AS r_dim, '' AS r_val, " + rollupAggs + " FROM " + src + " HAVING r_n > 0)", args}}
	for i, id := range rollupDims {
		d := "d" + strconv.Itoa(i)
		out = append(out, stmt{head + "'" + id + "' AS r_dim, toString(" + d + ") AS r_val, " + rollupAggs +
			" FROM " + src + " GROUP BY " + d + ")", args})
	}
	return out
}

type stmt struct {
	sql  string
	args []any
}

// rollupStaleSQL lists (org, site, day, current token, latest generation) of the days whose rollup is missing or was
// computed for another token, newest first, for days before cut: days with events, token over the day and its
// neighbours (as servedDays).
func rollupStaleSQL() string {
	toks := "SELECT org_id, site_id, day, sum(n) AS tok FROM (SELECT org_id, site_id, day, n, 1 AS own FROM event_days" +
		" UNION ALL SELECT org_id, site_id, day + 1, n, 0 FROM event_days UNION ALL SELECT org_id, site_id, day - 1, n, 0 FROM event_days)" +
		" WHERE day < ? GROUP BY org_id, site_id, day HAVING max(own) = 1"
	return "SELECT t.org_id, t.site_id, t.day, t.tok, s.s_gen FROM (" + toks + ") AS t LEFT JOIN (SELECT org_id, site_id, day, argMax(tok, gen) AS s_tok, max(gen) AS s_gen" +
		" FROM rollup_state WHERE kind = '" + rollupSession + "' GROUP BY org_id, site_id, day) AS s ON t.org_id = s.org_id AND t.site_id = s.site_id" +
		" AND t.day = s.day WHERE t.tok != s.s_tok ORDER BY t.day DESC, t.org_id, t.site_id LIMIT " + strconv.Itoa(rollupBatch)
}

// RefreshRollups computes the missing and outdated days of the rollup that are closed at now (the next day is over
// too, as visits continue across midnight), newest first, up to rollupPassMax days. It reads each token before the
// day's rows, so rows newer than the token only make the result outdated (recomputed next time), never wrong. Returns
// the number of days computed.
func (e *Engine) RefreshRollups(ctx context.Context, now time.Time) (int, error) {
	// The read settings of report queries (Engine.queryContext) without its timeout: a big day may take longer.
	ctx = ch.Context(ctx, ch.WithSettings(ch.Settings{
		"max_bytes_before_external_group_by":          1 << 30,
		"max_memory_usage":                            4 << 30,
		"do_not_merge_across_partitions_select_final": 1,
		"optimize_move_to_prewhere_if_final":          0, // sessionsSource filters merged rows
	}))
	cut := now.UTC().Add(-rollupDelay).Truncate(oneDay) // days before it are closed
	done := 0
	type item struct {
		org, site uint32
		day       time.Time
		tok, old  uint64 // current token, latest generation
	}
	seen := map[[3]int64]bool{} // a day listed again after its computation: tokens moved meanwhile, next pass
	for done < rollupPassMax {
		rows, err := e.conn.Query(ctx, rollupStaleSQL(), cut.Add(-oneDay))
		if err != nil {
			return done, fmt.Errorf("rollup: list stale days: %w", err)
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.org, &it.site, &it.day, &it.tok, &it.old); err != nil {
				_ = rows.Close()
				return done, fmt.Errorf("rollup: list stale days: %w", err)
			}
			items = append(items, it)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return done, fmt.Errorf("rollup: list stale days: %w", err)
		}
		items = slices.DeleteFunc(items, func(it item) bool { return seen[[3]int64{int64(it.org), int64(it.site), it.day.Unix()}] })
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			seen[[3]int64{int64(it.org), int64(it.site), it.day.Unix()}] = true
			if err := e.computeRollup(ctx, "", nil, it.org, it.site, it.day.UTC(), it.tok, it.old); err != nil {
				return done, fmt.Errorf("rollup: site %d day %s: %w", it.site, it.day.Format(dateLayout), err)
			}
			done++
		}
	}
	if e.zones != nil && done < rollupPassMax {
		n, err := e.refreshZoneRollups(ctx, cut, rollupPassMax-done)
		done += n
		if err != nil {
			return done, err
		}
	}
	return done, nil
}

// SiteLister lists every site with its time zone (e.g. *sites.Registry).
type SiteLister interface {
	AllSites() []sites.Site
}

// UseSiteZones makes RefreshRollups also compute the days of every site outside UTC in the site's own time zone, so
// its reports by day, week or month in that zone (the Overview chart) read the rollup too.
func (e *Engine) UseSiteZones(l SiteLister) { e.zones = l }

// refreshZoneRollups computes the missing and outdated local days of the sites outside UTC, newest first,
// at most limit days. A local day is closed, and its token the sum of, its tokenDays (the rule of UTC days).
// ponytail: two small lookups per non-UTC site and pass; batch them per org if instances grow to thousands of such
// sites. Days of a zone a site no longer has stay until retention (never read unless their tokens still match, which
// keeps them correct).
func (e *Engine) refreshZoneRollups(ctx context.Context, cut time.Time, limit int) (int, error) {
	done := 0
	for _, s := range e.zones.AllSites() {
		if s.Kind == sites.KindGroup || s.Timezone == "" || s.Timezone == "UTC" || !tzRe.MatchString(s.Timezone) {
			continue
		}
		loc, err := time.LoadLocation(s.Timezone)
		if err != nil {
			continue
		}
		toks := map[time.Time]uint64{}
		rows, err := e.conn.Query(ctx, "SELECT day, sum(n) FROM event_days WHERE org_id = ? AND site_id = ? GROUP BY day", s.OrgID, s.ID)
		if err != nil {
			return done, fmt.Errorf("rollup: tokens of site %d: %w", s.ID, err)
		}
		for rows.Next() {
			var d time.Time
			var n uint64
			if err := rows.Scan(&d, &n); err != nil {
				_ = rows.Close()
				return done, fmt.Errorf("rollup: tokens of site %d: %w", s.ID, err)
			}
			toks[d.UTC()] = n
		}
		_ = rows.Close()
		state := map[time.Time][2]uint64{} // tok, latest generation per local day
		rows, err = e.conn.Query(ctx, "SELECT day, argMax(tok, gen), max(gen) FROM rollup_state WHERE org_id = ? AND site_id = ? AND kind = ? GROUP BY day",
			s.OrgID, s.ID, zoneKind(rollupSession, s.Timezone))
		if err != nil {
			return done, fmt.Errorf("rollup: states of site %d: %w", s.ID, err)
		}
		for rows.Next() {
			var d time.Time
			var v [2]uint64
			if err := rows.Scan(&d, &v[0], &v[1]); err != nil {
				_ = rows.Close()
				return done, fmt.Errorf("rollup: states of site %d: %w", s.ID, err)
			}
			state[d.UTC()] = v
		}
		_ = rows.Close()
		// The local days overlapping a UTC day with events, newest first.
		seen := map[time.Time]bool{}
		var days []time.Time
		for u := range toks {
			for t := u; t.Before(u.Add(oneDay)); {
				l := t.In(loc)
				ls := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc).UTC()
				if !seen[ls] {
					seen[ls] = true
					days = append(days, ls)
				}
				t = nextDay(ls, loc)
			}
		}
		slices.SortFunc(days, func(a, b time.Time) int { return b.Compare(a) })
		for _, ls := range days {
			td := tokenDays(rollupSession, ls, nextDay(ls, loc))
			if !td[len(td)-1].Before(cut) {
				continue // not closed yet
			}
			var tok uint64
			for _, u := range td {
				tok += toks[u]
			}
			st := state[dayDate(ls, loc)]
			if tok == 0 || st[0] == tok {
				continue
			}
			if err := e.computeRollup(ctx, s.Timezone, loc, s.OrgID, s.ID, ls, tok, st[1]); err != nil {
				return done, fmt.Errorf("rollup: site %d local day %s: %w", s.ID, dayDate(ls, loc).Format(dateLayout), err)
			}
			if done++; done >= limit {
				return done, nil
			}
		}
	}
	return done, nil
}

// computeRollup writes one site's day as a new generation (unix ms, after the previous one old), then its
// state with the token it was computed for (the commit marker). Tokens are compared for equality only: retention
// removes the tokens of deleted days, so a session-mode token (a sum over neighbours) can shrink. Every older
// generation is deleted once the new state is written: after a GDPR erasure no state may keep the erased visitor's
// hashes. Old generations are stale anyway (computed only when the token moved); UTC queries pick the latest
// generation in the same query.
// ponytail: a local-day query that pinned generation old (servedDays) just before this recompute reads that day as
// empty for that one query; it needs the token to move and a whole day to be recomputed between two statements.
// ponytail: a session token that shrinks (retention) and grows back to exactly the computed value before the next run
// would serve that generation; needs inserts of exactly the removed count into the neighbour days within minutes.
func (e *Engine) computeRollup(ctx context.Context, zone string, loc *time.Location, orgID, siteID uint32, start time.Time, tok, old uint64) error {
	gen := max(uint64(time.Now().UnixMilli()), old+1)
	key, d := zoneKind(rollupSession, zone), dayDate(start, loc) // the day starting at start (local days: zone's midnight)
	for _, s := range e.cat.rollupInserts(key, orgID, siteID, d, start, nextDay(start, loc), gen) {
		if err := e.conn.Exec(ctx, s.sql, s.args...); err != nil {
			return err
		}
	}
	if err := e.conn.Exec(ctx, "INSERT INTO rollup_state (org_id, site_id, day, kind, tok, gen) VALUES (?, ?, ?, ?, ?, ?)",
		orgID, siteID, d, key, tok, gen); err != nil {
		return err
	}
	if old == 0 {
		return nil
	}
	return e.conn.Exec(ctx, "DELETE FROM rollup_days WHERE org_id = ? AND site_id = ? AND day = ? AND kind = ? AND gen < ?",
		orgID, siteID, d, key, gen)
}

// RollupJob keeps the rollup current on one pod at a time.
type RollupJob struct {
	Engine *Engine
	Lock   interface {
		TryAdvisoryLock(context.Context, int64) (func(), bool, error)
	}
	Log      *slog.Logger
	Interval time.Duration // default 5 minutes
}

// RollupLockKey is the Postgres advisory lock key of the rollup job ("adnekrol").
const RollupLockKey int64 = 0x61646e656b726f6c

// Run refreshes 1 minute after start, then every Interval, until ctx is done. Errors are logged; the next run retries.
// ponytail: one pod computes every site sequentially; shard by org if a pass outgrows the interval.
func (j *RollupJob) Run(ctx context.Context) error {
	every := j.Interval
	if every <= 0 {
		every = 5 * time.Minute
	}
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if n, err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
				j.Log.Warn("rollup refresh failed", "days", n, "err", err)
			} else if n > 0 {
				j.Log.Info("rollup refreshed", "days", n)
			}
			t.Reset(every)
		}
	}
}

// RunOnce refreshes the rollup if no other pod holds the lock.
func (j *RollupJob) RunOnce(ctx context.Context) (int, error) {
	unlock, ok, err := j.Lock.TryAdvisoryLock(ctx, RollupLockKey)
	if err != nil || !ok {
		return 0, err
	}
	defer unlock()
	return j.Engine.RefreshRollups(ctx, time.Now())
}
