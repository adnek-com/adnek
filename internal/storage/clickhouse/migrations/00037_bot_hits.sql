-- +goose NO TRANSACTION
-- +goose Up
-- Bot hits (docs/tracking/bots-and-ai.md): crawlers, AI fetchers and scripts seen by the tracker (bots that run JavaScript)
-- or in server logs (log import, CloudFront logs, Cloudflare Logpush or Worker). No IP and no user agent: the bot's
-- product token (bot), its category (internal/bots), the host and path, the response status when known (0 for
-- tracker hits) and the source. A re-import writes the same hit ids again: rows collapse on merge and reports read
-- with FINAL. Kept 13 months (bot hits hold no personal data); site deletion and the site's retention remove them
-- earlier (storage/clickhouse).
CREATE TABLE IF NOT EXISTS bot_hits (
    org_id   UInt32,
    site_id  UInt32,
    ts       DateTime64(3, 'UTC'),
    hit_id   UUID,
    bot      LowCardinality(String),
    category LowCardinality(String),
    host     LowCardinality(String),
    path     String,
    status   UInt16,
    source   LowCardinality(String)
)
ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (org_id, site_id, toDate(ts), hit_id)
TTL toDateTime(ts) + INTERVAL 13 MONTH DELETE;

-- +goose Down
DROP TABLE IF EXISTS bot_hits;