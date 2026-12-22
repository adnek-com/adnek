-- +goose NO TRANSACTION
-- +goose Up
-- The rolling-update alias of visits under its old name (00012) served pods of the release before; none reads it now.
DROP TABLE IF EXISTS sessions;

-- +goose Down
CREATE TABLE IF NOT EXISTS sessions AS visits ENGINE = Merge(currentDatabase(), '^visits$');
