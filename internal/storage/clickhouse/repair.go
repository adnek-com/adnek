package clickhouse

import (
	"context"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
)

// visitsSelect is the query of visits_mv (current since migration 00035): the visit rows of a set of events; a passive
// event with session_id 0 (visitless, ingest.joinsOnly) makes none.
// RepairSessions runs it over events FINAL; a migration that changes the view must change it here too
// (sessions_integration_test.go compares a repaired day with the view's rows).
const visitsSelect = `SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    countIf(type NOT IN ('product_view', 'page_engagement', 'content_impression', 'app_install', 'app_update', 'refund', 'form', 'media', 'exception')) AS actions,
    countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language,
    countIf(type = 'order') AS orders, countIf(type = 'cart_update') AS carts, sumIf(revenue, type IN ('order', 'refund')) AS revenue,
    any(app_version) AS app_version, any(app_build) AS app_build, any(platform) AS platform,
    countIf(type = 'app_install') AS installs, countIf(type = 'app_update') AS updates,
    countIf(type = 'exception') AS exceptions, countIf(type = 'exception' AND props['fatal'] = '1') AS crashes
FROM events FINAL WHERE NOT (session_id = 0 AND type IN ('product_view', 'page_engagement', 'content_impression', 'form', 'media', 'exception'))`

// RepairSessions rebuilds the visit rows (visits table) of the UTC days [from, to] from the deduplicated events and bumps
// the change tokens of every site with events on those days, so the daily rollups recompute them.
// First it applies the rule that passive events never open a visit to the day (detachPassiveVisits).
// It is for closed days: events written to a day while it runs may be counted twice, so
// days from today on are refused. Returns the number of days repaired.
// ponytail: one day per statement over all sites; restrict it to a site when single days get too large.
func (db *DB) RepairSessions(ctx context.Context, from, to, now time.Time) (int, error) {
	from, to = from.UTC().Truncate(24*time.Hour), to.UTC().Truncate(24*time.Hour)
	if !to.Before(now.UTC().Truncate(24 * time.Hour)) {
		return 0, fmt.Errorf("repair sessions: %s is not closed yet (repair days before today, UTC)", to.Format(time.DateOnly))
	}
	n := 0
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		if err := db.detachPassiveVisits(ctx, d); err != nil {
			return n, fmt.Errorf("repair sessions %s: %w", d.Format(time.DateOnly), err)
		}
		if err := db.Conn.Exec(ctx, "DELETE FROM visits WHERE toDate(start) = ?", d); err != nil {
			return n, fmt.Errorf("repair sessions %s: delete: %w", d.Format(time.DateOnly), err)
		}
		if err := db.Conn.Exec(ctx, "INSERT INTO visits "+visitsSelect+
			" AND toDate(ts) = ? GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id", d); err != nil {
			return n, fmt.Errorf("repair sessions %s: insert: %w", d.Format(time.DateOnly), err)
		}
		if err := db.Conn.Exec(ctx, "INSERT INTO event_days (org_id, site_id, day, n) SELECT org_id, site_id, toDate(?), 1"+
			" FROM events WHERE toDate(ts) = ? GROUP BY org_id, site_id", d, d); err != nil {
			return n, fmt.Errorf("repair sessions %s: touch rollup days: %w", d.Format(time.DateOnly), err)
		}
		n++
	}
	return n, nil
}

// pageOnlyTypes are the passive types that never open a visit (ingest.joinsOnly) apart from exceptions, whose app
// visits may consist of a crash alone.
const pageOnlyTypes = "('page_engagement', 'product_view', 'content_impression', 'form', 'media')"

// detachPassiveVisits makes the events of day d of visits that hold nothing but pageOnlyTypes visitless (session_id 0):
// such a visit was opened by a passive event alone (a tab left open past the timeout), which ingest no longer does, so
// the rebuild writes no visit row for it and event-level reports (visits, journeys, retention) stop counting it. A
// visit's other days are read too (a visit crosses midnight), so a visit whose pageview is the evening before keeps
// its night's rows. ALTER UPDATE (session_id is no key column) waits for the rewrite (mutations_sync).
// ponytail: a visit longer than the day around d (a heartbeat for over a day) loses its rows of d; keep a
// list of the visit's days if that turns up.
func (db *DB) detachPassiveVisits(ctx context.Context, d time.Time) error {
	var ids []uint64
	rows, err := db.Conn.Query(ctx, "SELECT session_id FROM events WHERE ts >= ? AND ts < ? AND session_id != 0 GROUP BY session_id"+
		" HAVING countIf(type NOT IN "+pageOnlyTypes+") = 0 AND countIf(toDate(ts) = ?) > 0", d.AddDate(0, 0, -1), d.AddDate(0, 0, 2), d)
	if err != nil {
		return fmt.Errorf("find passive visits: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("find passive visits: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	ctx = ch.Context(ctx, ch.WithSettings(ch.Settings{"mutations_sync": 2}))
	if err := db.Conn.Exec(ctx, "ALTER TABLE events UPDATE session_id = 0 WHERE toDate(ts) = ? AND has(?, session_id)", d, ids); err != nil {
		return fmt.Errorf("detach passive visits: %w", err)
	}
	return nil
}
