-- +goose NO TRANSACTION
-- +goose Up
-- Remember the last 1000 inserts so a retried batch (same insert_deduplication_token) is dropped and reports
-- can read without FINAL. Replicated tables use replicated_deduplication_window instead (default 1000).
ALTER TABLE events MODIFY SETTING non_replicated_deduplication_window = 1000;

-- +goose Down
ALTER TABLE events RESET SETTING non_replicated_deduplication_window;
