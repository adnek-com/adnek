-- +goose NO TRANSACTION
-- +goose Up
-- Apps: the connection when the event happened (app.network_type: wifi, cellular, ethernet, other, offline). Per
-- event, not visit-level: the network changes within a visit, so no sessions column. Older rows and websites hold "".
ALTER TABLE events ADD COLUMN IF NOT EXISTS network_type LowCardinality(String);

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS network_type;
