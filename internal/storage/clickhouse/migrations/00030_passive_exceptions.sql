-- +goose NO TRANSACTION
-- +goose Up
-- Exceptions are passive (no action, no bounce effect) and never open a visit (adnek-internal design/errors.md §5.3):
-- one that joined no live visit is stored with session_id 0 and gets no visit row. Visit rows written before keep
-- counting their exceptions as actions (repair-sessions rebuilds closed days with the new rule). MODIFY QUERY swaps
-- the view in place, without a gap; workers of the previous release only write exceptions inside visits, which the
-- new query reads as before. The query is 00024's (forms and media passive) plus these two changes;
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
WHERE NOT (type = 'exception' AND session_id = 0)
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;

-- +goose Down
ALTER TABLE visits_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    countIf(type NOT IN ('product_view', 'page_engagement', 'content_impression', 'app_install', 'app_update', 'refund', 'form', 'media')) AS actions,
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
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;
