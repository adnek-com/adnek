-- +goose NO TRANSACTION
-- +goose Up
-- Heatmaps (docs/tracking/heatmaps.md): counts per site, page URL (no query), device class (viewport width), kind
-- and hour, with no visitor, visit or user id, so visitor erasure has nothing to delete here. Rows with the same key
-- add up on merge (SummingMergeTree on n), so the table stays as small as the distinct points; reports sum n and read
-- without FINAL. click: selector, x/y in % of the element, px/py the page position (px in ‰ of the document width,
-- py in CSS px); move: px/py of a cell; scroll: a page view's reach grew from reach_from to reach_to (% of the
-- document height), the first step of a page view starts at 0. The retention job and site deletion remove rows with
-- the site's events (storage/clickhouse).
CREATE TABLE IF NOT EXISTS heatmaps (
    org_id     UInt32,
    site_id    UInt32,
    hour       DateTime('UTC'),
    url        String,
    device     LowCardinality(String),
    kind       LowCardinality(String),
    selector   String,
    x          UInt8,
    y          UInt8,
    px         UInt16,
    py         UInt32,
    reach_from UInt8,
    reach_to   UInt8,
    n          UInt64
)
ENGINE = SummingMergeTree(n)
PARTITION BY toYYYYMM(hour)
ORDER BY (org_id, site_id, url, device, kind, hour, selector, x, y, px, py, reach_from, reach_to)
-- A retried batch (same insert_deduplication_token) is dropped, as for events (00003).
SETTINGS non_replicated_deduplication_window = 1000;

-- +goose Down
DROP TABLE IF EXISTS heatmaps;
