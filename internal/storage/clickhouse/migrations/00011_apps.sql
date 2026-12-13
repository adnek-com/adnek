-- +goose NO TRANSACTION
-- +goose Up
-- Mobile and desktop apps (docs/tracking/mobile-apps.md). App version, build and platform are visit-level like the
-- device fields (stamped by ingest from the visit's first action); websites store "". Older rows hold "".
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS app_version LowCardinality(String),
    ADD COLUMN IF NOT EXISTS app_build LowCardinality(String),
    ADD COLUMN IF NOT EXISTS platform LowCardinality(String);

-- Visit rows: the app context (any) and the app counters (sum) the catalog reads in session mode (s_inst, s_upd,
-- s_exc, s_crash). No app event existed before this migration, so old rows need no backfill.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS app_version SimpleAggregateFunction(any, LowCardinality(String)),
    ADD COLUMN IF NOT EXISTS app_build SimpleAggregateFunction(any, LowCardinality(String)),
    ADD COLUMN IF NOT EXISTS platform SimpleAggregateFunction(any, LowCardinality(String)),
    ADD COLUMN IF NOT EXISTS installs SimpleAggregateFunction(sum, UInt64),
    ADD COLUMN IF NOT EXISTS updates SimpleAggregateFunction(sum, UInt64),
    ADD COLUMN IF NOT EXISTS exceptions SimpleAggregateFunction(sum, UInt64),
    ADD COLUMN IF NOT EXISTS crashes SimpleAggregateFunction(sum, UInt64);

-- app_install and app_update are passive (no action, no bounce effect; event.PassiveTypesSQL). storage/clickhouse
-- sessionsSelect repeats this query.
ALTER TABLE sessions_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    countIf(type NOT IN ('product_view', 'page_engagement', 'content_impression', 'app_install', 'app_update')) AS actions,
    countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language,
    countIf(type = 'order') AS orders, countIf(type = 'cart_update') AS carts, sumIf(revenue, type = 'order') AS revenue,
    any(app_version) AS app_version, any(app_build) AS app_build, any(platform) AS platform,
    countIf(type = 'app_install') AS installs, countIf(type = 'app_update') AS updates,
    countIf(type = 'exception') AS exceptions, countIf(type = 'exception' AND props['fatal'] = '1') AS crashes
FROM events
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;

-- One stack trace sample per exception group and app version: the latest wins (ReplacingMergeTree on ts; read with
-- FINAL). The retention job and site deletion remove samples with the site's events (storage/clickhouse).
CREATE TABLE IF NOT EXISTS app_exception_stacks (
    org_id      UInt32,
    site_id     UInt32,
    fingerprint String,
    app_version LowCardinality(String),
    ts          DateTime64(3, 'UTC'),
    type        String,
    message     String,
    stack       String CODEC(ZSTD(3))
)
ENGINE = ReplacingMergeTree(ts)
ORDER BY (org_id, site_id, fingerprint, app_version);

-- +goose Down
DROP TABLE IF EXISTS app_exception_stacks;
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
ALTER TABLE sessions
    DROP COLUMN IF EXISTS app_version, DROP COLUMN IF EXISTS app_build, DROP COLUMN IF EXISTS platform,
    DROP COLUMN IF EXISTS installs, DROP COLUMN IF EXISTS updates, DROP COLUMN IF EXISTS exceptions, DROP COLUMN IF EXISTS crashes;
ALTER TABLE events DROP COLUMN IF EXISTS app_version, DROP COLUMN IF EXISTS app_build, DROP COLUMN IF EXISTS platform;
