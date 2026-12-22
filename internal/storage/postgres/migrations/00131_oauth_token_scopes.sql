-- +goose Up
-- An access token issued by a refresh that asked for fewer scopes (RFC 6749 §6) carries the narrower set; NULL means
-- the grant's scopes (every other token, and tokens of older releases).
ALTER TABLE oauth_tokens ADD COLUMN scopes text[];

-- +goose Down
ALTER TABLE oauth_tokens DROP COLUMN scopes;
