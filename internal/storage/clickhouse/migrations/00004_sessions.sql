-- +goose NO TRANSACTION
-- +goose Up
-- One row per visit and UTC day, filled from events by sessions_mv, for session-mode reports (bounce rate,
-- visit duration, visit-level breakdowns) without regrouping raw events. The semantic
-- layer reads it with FINAL and stitches the rows of visits across midnight (semantic.sessionsSource).
-- Visit-level columns are constant within a visit (stamped from its first action by ingest), hence any().
-- Rows never span a UTC day: the view groups by toDate(ts), so a key (and a visit day) never spans partitions.
CREATE TABLE IF NOT EXISTS sessions (
    org_id          UInt32,
    site_id         UInt32,
    session_id      UInt64,
    start           SimpleAggregateFunction(min, DateTime64(3, 'UTC')),
    end             SimpleAggregateFunction(max, DateTime64(3, 'UTC')),
    visitor_id      SimpleAggregateFunction(any, UInt64),
    actions         SimpleAggregateFunction(sum, UInt64),
    pageviews       SimpleAggregateFunction(sum, UInt64),
    events          SimpleAggregateFunction(sum, UInt64),
    outlinks        SimpleAggregateFunction(sum, UInt64),
    downloads       SimpleAggregateFunction(sum, UInt64),
    entry_path      SimpleAggregateFunction(any, String),
    referrer_host   SimpleAggregateFunction(any, String),
    channel         SimpleAggregateFunction(any, LowCardinality(String)),
    utm_source      SimpleAggregateFunction(any, LowCardinality(String)),
    utm_medium      SimpleAggregateFunction(any, LowCardinality(String)),
    utm_campaign    SimpleAggregateFunction(any, String),
    utm_term        SimpleAggregateFunction(any, String),
    utm_content     SimpleAggregateFunction(any, String),
    country         SimpleAggregateFunction(any, LowCardinality(String)),
    region          SimpleAggregateFunction(any, LowCardinality(String)),
    city            SimpleAggregateFunction(any, String),
    device_type     SimpleAggregateFunction(any, LowCardinality(String)),
    os              SimpleAggregateFunction(any, LowCardinality(String)),
    browser         SimpleAggregateFunction(any, LowCardinality(String)),
    browser_version SimpleAggregateFunction(any, LowCardinality(String)),
    screen          SimpleAggregateFunction(any, LowCardinality(String)),
    language        SimpleAggregateFunction(any, LowCardinality(String))
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(start)
ORDER BY (org_id, site_id, toDate(start), session_id)
SETTINGS non_replicated_deduplication_window = 1000;

-- Runs once per INSERT block into events. A retried INSERT that events drops by its insert_deduplication_token
-- still runs the view (measured on 25.8), so WriteEvents sets deduplicate_blocks_in_dependent_materialized_views
-- and sessions keeps its own deduplication window (above): the view's block inherits the token and is dropped too.
-- A queue redelivery after a successful INSERT is not dropped: unlike events (ReplacingMergeTree), sessions never
-- collapse it, so it over-counts actions until rebuilt.
CREATE MATERIALIZED VIEW IF NOT EXISTS sessions_mv TO sessions AS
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

-- Backfill the events written before the view existed. The GROUP BY follows the events sorting key, so it
-- streams with bounded memory (~1.6 GB at 100M events): ~2.3 s per 1M events on the benchmark laptop, i.e. about
-- 4 minutes at 100M. Events written by a concurrently running worker between the CREATE above and this read
-- are counted twice (single-process installs migrate before the worker starts, so none there).
-- ponytail: one statement for all data; for installs far beyond 100M events, run it per month partition
-- (WHERE toYYYYMM(ts) = …) from a maintenance window instead.
INSERT INTO sessions
SELECT org_id, site_id, session_id, min(ts) AS start, max(ts) AS end, visitor_id,
    count() AS actions, countIf(type = 'pageview') AS pageviews, countIf(type = 'event') AS events,
    countIf(type = 'outlink') AS outlinks, countIf(type = 'download') AS downloads,
    any(entry_path) AS entry_path, any(referrer_host) AS referrer_host, any(channel) AS channel,
    any(utm_source) AS utm_source, any(utm_medium) AS utm_medium, any(utm_campaign) AS utm_campaign,
    any(utm_term) AS utm_term, any(utm_content) AS utm_content, any(country) AS country, any(region) AS region,
    any(city) AS city, any(device_type) AS device_type, any(os) AS os, any(browser) AS browser,
    any(browser_version) AS browser_version, any(screen) AS screen, any(language) AS language
FROM events
GROUP BY org_id, site_id, toDate(ts), visitor_id, session_id
SETTINGS optimize_aggregation_in_order = 1;

-- +goose Down
DROP VIEW IF EXISTS sessions_mv;
DROP TABLE IF EXISTS sessions;
