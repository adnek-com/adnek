-- +goose NO TRANSACTION
-- +goose Up
-- Passive events never open a visit: besides website and backend exceptions (00030), product views, content
-- impressions, forms and media that joined no live visit are stored with session_id 0 (ingest.joinsOnly; an
-- engagement report without a visit is dropped), and no passive row with session_id 0 gets a visit row
-- (engagement is listed for the rows repair-sessions makes visitless). Visits written before by such an event alone
-- (a tab left open past the timeout: "0 s, 0 actions") stay until repair-sessions rebuilds their days (it moves their
-- events to session_id 0).
-- MODIFY QUERY swaps the view in place, without a gap; the query is 00030's with the WHERE widened;
-- storage/clickhouse.visitsSelect repeats it.
ALTER TABLE visits_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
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
FROM events
WHERE NOT (session_id = 0 AND type IN ('product_view', 'page_engagement', 'content_impression', 'form', 'media', 'exception'))
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;

-- +goose Down
ALTER TABLE visits_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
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
FROM events
WHERE NOT (type = 'exception' AND session_id = 0)
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;
