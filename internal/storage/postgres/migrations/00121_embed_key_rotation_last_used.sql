-- +goose Up
-- Embed token key rotation (iam.EmbedAuth): when each secret key was first seen by a server, by a keyed fingerprint
-- (never the key). Tokens of ADNEK_SECRET_KEY_PREVIOUS verify only if issued before the current key was first seen,
-- so a restart does not reopen the window. Instance data, no tenant column and no row-level security (like
-- daily_salts). And the last use of each embed profile (AI access), recorded at most once a minute. Old pods neither
-- read nor write either.
CREATE TABLE secret_keys (
    fingerprint   text PRIMARY KEY CHECK (fingerprint ~ '^[0-9a-f]{64}$'),
    first_seen_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE embed_profiles ADD COLUMN last_used_at timestamptz;

-- +goose Down
ALTER TABLE embed_profiles DROP COLUMN last_used_at;
DROP TABLE secret_keys;
