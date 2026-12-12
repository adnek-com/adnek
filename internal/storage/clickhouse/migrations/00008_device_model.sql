-- +goose NO TRANSACTION
-- +goose Up
-- Client Hints: the device model (Pixel 8, SM-S918B) that Chromium's reduced user
-- agent hides, from the hints or uap-go. Visit-level like the other device fields (stamped by ingest from the visit's
-- first action), but read from events, not sessions, as are os_version and the reports by OS version: a sessions
-- column would stay empty for every visit before this migration. Rows written before it hold "".
ALTER TABLE events ADD COLUMN IF NOT EXISTS device_model LowCardinality(String);

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS device_model;
