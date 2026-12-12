-- +goose Up
-- One-time links: the setup wizard token, account setup links for users created by the CLI,
-- password reset and email verification links. Only the SHA-256 is stored; a link is used at most once.
CREATE TABLE auth_links (
    token_hash bytea PRIMARY KEY,
    purpose    text NOT NULL CHECK (purpose IN ('setup', 'account_setup', 'password_reset', 'email_verify')),
    user_id    bigint REFERENCES users ON DELETE CASCADE,   -- NULL only for 'setup' (no user exists yet)
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    CHECK ((purpose = 'setup') = (user_id IS NULL))
);
CREATE INDEX auth_links_user_idx ON auth_links (user_id) WHERE user_id IS NOT NULL;

-- +goose Down
DROP TABLE auth_links;
