-- +goose NO TRANSACTION
-- +goose Up
-- Visit-level entry page: the path of the session's first event (set by the ingest worker on every row).
ALTER TABLE events ADD COLUMN IF NOT EXISTS entry_path String DEFAULT '' AFTER utm_content;

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS entry_path;
