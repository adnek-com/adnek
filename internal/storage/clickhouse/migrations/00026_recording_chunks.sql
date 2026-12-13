-- +goose NO TRANSACTION
-- +goose Up
-- Session recordings (docs/tracking/recordings.md): one row per uploaded part of gzip-compressed rrweb events. data
-- holds the bytes when no object storage is configured, else it is empty and the object lives under
-- event.RecordingChunk.RecordingObjectKey. A retried upload collapses on merge (reads take one row per seq and part).
-- The recordings retention job deletes old rows (ADNEK_RECORDINGS_RETENTION_DAYS); GDPR erasure, site deletion and the
-- site's event retention delete them with the visit (storage/clickhouse).
CREATE TABLE IF NOT EXISTS recording_chunks (
    org_id       UInt32,
    site_id      UInt32,
    recording_id UUID,
    seq          UInt16,
    part         UInt8,
    parts        UInt8,
    session_id   UInt64,
    visitor_id   UInt64,
    ts           DateTime64(3, 'UTC'),
    start_ms     Int64,
    end_ms       Int64,
    path         String,
    bytes        UInt32,
    data         String CODEC(NONE),
    INDEX idx_session session_id TYPE bloom_filter GRANULARITY 4
) ENGINE = ReplacingMergeTree
PARTITION BY toYYYYMM(ts)
ORDER BY (org_id, site_id, recording_id, seq, part);

-- +goose Down
DROP TABLE IF EXISTS recording_chunks;
