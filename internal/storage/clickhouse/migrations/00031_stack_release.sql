-- +goose NO TRANSACTION
-- +goose Up
-- Stack samples per release (adnek-internal design/errors.md §7) and with the visitor of the sample's exception, so
-- GDPR erasure by visitor removes exactly their samples (D7). Additive: workers of the previous release insert without
-- the columns (release '', visitor_id 0) and readers of the previous release do not select them. The sorting key (the
-- ReplacingMergeTree's deduplication key) gains release as its last column, which an ALTER may do only for a column
-- it adds, so one sample is kept per org, site, fingerprint, app version and release (apps: release is the app
-- version unless one was sent). Rows written before read release ''; their group's next exception adds a new sample.
ALTER TABLE app_exception_stacks
    ADD COLUMN release LowCardinality(String),
    ADD COLUMN visitor_id UInt64,
    MODIFY ORDER BY (org_id, site_id, fingerprint, app_version, release);

-- +goose Down
-- The sorting key keeps release (ClickHouse cannot drop a key column); old pods ignore both columns.
SELECT 1;
