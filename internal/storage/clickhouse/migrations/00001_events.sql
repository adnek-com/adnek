-- +goose NO TRANSACTION
-- +goose Up
-- HA: create the database with ENGINE = Replicated('/clickhouse/databases/{uuid}', '{shard}', '{replica}')
-- so MergeTree tables are replicated automatically (no migration change needed).
-- ReplacingMergeTree collapses queue redeliveries (event_id is part of the sorting key) on merge only;
-- reports read without FINAL since 00003 (insert dedup token); realtime keeps FINAL.
-- ponytail: no TTL yet; add per-site retention (TTL or scheduled lightweight deletes) later.
CREATE TABLE IF NOT EXISTS events (
    org_id          UInt32,
    site_id         UInt32,
    ts              DateTime64(3, 'UTC'),
    event_id        UUID,
    session_id      UInt64,
    visitor_id      UInt64,
    user_id         String,
    type            LowCardinality(String),
    name            String,
    url             String,
    path            String,
    host            LowCardinality(String),
    title           String,
    referrer        String,
    referrer_host   String,
    channel         LowCardinality(String),
    utm_source      LowCardinality(String),
    utm_medium      LowCardinality(String),
    utm_campaign    String,
    utm_term        String,
    utm_content     String,
    country         LowCardinality(String),
    region          LowCardinality(String),
    city            String,
    device_type     LowCardinality(String),
    os              LowCardinality(String),
    os_version      LowCardinality(String),
    browser         LowCardinality(String),
    browser_version LowCardinality(String),
    screen          LowCardinality(String),
    language        LowCardinality(String),
    ai_agent        LowCardinality(String),
    value           Float64,
    duration_ms     UInt32,
    props           Map(LowCardinality(String), String),
    consent         UInt8
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (org_id, site_id, toDate(ts), visitor_id, ts, event_id);

-- +goose Down
DROP TABLE IF EXISTS events;
