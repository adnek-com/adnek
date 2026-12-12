-- +goose NO TRANSACTION
-- +goose Up
-- Ecommerce. Order and cart totals live on the event row (type order / cart_update),
-- in the site currency; line items and product views in ecommerce_items. Old rows read the defaults.
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS revenue Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS revenue_subtotal Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS revenue_tax Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS revenue_shipping Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS revenue_discount Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS order_id String DEFAULT '',
    ADD COLUMN IF NOT EXISTS currency LowCardinality(String) DEFAULT '';

-- The ingest worker looks up order ids of a site before writing orders (duplicate orders are dropped): the bloom
-- filter skips the granules without them. Old rows have no order id, so the index needs no MATERIALIZE.
ALTER TABLE events ADD INDEX IF NOT EXISTS idx_order_id order_id TYPE bloom_filter GRANULARITY 4;

-- One row per product view (kind view), cart line (cart) or order line (order). The key collapses a re-sent
-- order (same site and order id, any time within the month partition) and queue redeliveries of views and carts
-- (same event id) on merge; reports read without FINAL like events (the worker already drops known order ids).
CREATE TABLE IF NOT EXISTS ecommerce_items (
    org_id     UInt32,
    site_id    UInt32,
    ts         DateTime64(3, 'UTC'),
    event_id   UUID,
    session_id UInt64,
    kind       LowCardinality(String),
    order_id   String,
    sku        String,
    name       String,
    category   String,
    price      Decimal(18, 4),
    quantity   UInt32,
    currency   LowCardinality(String)
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (org_id, site_id, kind, order_id, if(kind = 'order', toUUID('00000000-0000-0000-0000-000000000000'), event_id), sku)
SETTINGS non_replicated_deduplication_window = 1000;

-- Visit-level ecommerce counters for session-mode metrics (conversion rate, abandoned carts, revenue per visit).
-- Product views annotate a page and are no action of their own (bounce rate stays per page). Rows written before
-- this migration read 0 (no ecommerce events existed). MODIFY QUERY swaps the view in place, without a gap.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS orders SimpleAggregateFunction(sum, UInt64) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS carts SimpleAggregateFunction(sum, UInt64) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS revenue SimpleAggregateFunction(sum, Decimal(38, 4)) DEFAULT 0;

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

-- +goose Down
ALTER TABLE sessions_mv MODIFY QUERY
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    count() AS actions, countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language
FROM events
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id;
ALTER TABLE sessions DROP COLUMN IF EXISTS orders, DROP COLUMN IF EXISTS carts, DROP COLUMN IF EXISTS revenue;
DROP TABLE IF EXISTS ecommerce_items;
ALTER TABLE events DROP INDEX IF EXISTS idx_order_id;
ALTER TABLE events DROP COLUMN IF EXISTS revenue, DROP COLUMN IF EXISTS revenue_subtotal, DROP COLUMN IF EXISTS revenue_tax,
    DROP COLUMN IF EXISTS revenue_shipping, DROP COLUMN IF EXISTS revenue_discount, DROP COLUMN IF EXISTS order_id,
    DROP COLUMN IF EXISTS currency;
