-- +goose NO TRANSACTION
-- +goose Up
-- Change tokens per site and UTC day for the daily rollups (migration 00010, semantic/rollup.go). event_days_mv adds
-- the number of inserted events of every day an INSERT touches; deletes (GDPR erasure, retention) add 1 to the days
-- they change (storage/clickhouse), retention drops the tokens of the days it empties. A rollup day is read only
-- while the token it was computed for is still the current one, so late, duplicated or deleted events show through
-- the live path. n is a change counter, not an exact event count (touches add 1, retried blocks dropped by events may
-- still add here).
CREATE TABLE IF NOT EXISTS event_days (
    org_id  UInt32,
    site_id UInt32,
    day     Date,
    n       UInt64
)
ENGINE = SummingMergeTree
ORDER BY (org_id, site_id, day);

CREATE MATERIALIZED VIEW IF NOT EXISTS event_days_mv TO event_days AS
SELECT org_id, site_id, toDate(ts) AS day, count() AS n
FROM events
GROUP BY org_id, site_id, day;

-- The days written before the view existed. Reads only the sorting key columns (a few seconds per 100M events) and
-- takes no lock. Events a running worker writes meanwhile may be counted twice, which only bumps their tokens.
INSERT INTO event_days
SELECT org_id, site_id, toDate(ts) AS day, count() AS n
FROM events
GROUP BY org_id, site_id, day;

-- +goose Down
DROP VIEW IF EXISTS event_days_mv;
DROP TABLE IF EXISTS event_days;
