-- +goose NO TRANSACTION
-- +goose Up
-- The tracker or SDK that sent an event, <name>/<version> (web/1.4.0, flutter/0.1.1): the web tracker's sdk field or
-- an app's app.sdk, validated by the collector (event.CleanSDK). Per event: verify_install reports the versions seen.
-- Older rows, the Matomo endpoint and clients that send none hold "".
ALTER TABLE events ADD COLUMN IF NOT EXISTS sdk LowCardinality(String);

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS sdk;
