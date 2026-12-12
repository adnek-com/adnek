-- +goose NO TRANSACTION
-- +goose Up
-- Tracking extensions: page_engagement (engaged time + Web Vitals) and content_impression
-- rows annotate a visit and are no action of their own, like product views (event.PassiveTypesSQL): they do not count as
-- actions, so they never turn a bounce into an engaged visit. They still extend the visit's end (time on the last
-- page, like Matomo's heartbeat). Rows written before this migration hold no such events. MODIFY QUERY swaps the
-- view in place, without a gap.
ALTER TABLE sessions_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    countIf(type NOT IN ('product_view', 'page_engagement', 'content_impression')) AS actions,
    countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language,
    countIf(type = 'order') AS orders, countIf(type = 'cart_update') AS carts, sumIf(revenue, type = 'order') AS revenue
FROM events
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;

-- User ids (adnek('setUserId'), pseudonymised by the collector) are sparse: the bloom filter lets the GDPR tools
-- and user-id filters skip granules without them. Old rows have no user id, so the index needs no MATERIALIZE.
ALTER TABLE events ADD INDEX IF NOT EXISTS idx_user_id user_id TYPE bloom_filter GRANULARITY 4;

-- +goose Down
ALTER TABLE events DROP INDEX IF EXISTS idx_user_id;
ALTER TABLE sessions_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    countIf(type != 'product_view') AS actions, countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language,
    countIf(type = 'order') AS orders, countIf(type = 'cart_update') AS carts, sumIf(revenue, type = 'order') AS revenue
FROM events
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;
