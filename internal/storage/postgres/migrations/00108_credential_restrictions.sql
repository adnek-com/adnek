-- +goose Up
-- Restrictions of a token or OAuth grant over MCP (MCP concept §6.3, authz.Restrictions): toolsets, deny_classes,
-- write_mode, max_range_days, limits. They only narrow; '{}' restricts nothing. The authorization code carries the
-- consent's choice to the grant.
ALTER TABLE api_tokens ADD COLUMN restrictions jsonb NOT NULL DEFAULT '{}';
ALTER TABLE oauth_grants ADD COLUMN restrictions jsonb NOT NULL DEFAULT '{}';
ALTER TABLE oauth_codes ADD COLUMN restrictions jsonb NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE oauth_codes DROP COLUMN restrictions;
ALTER TABLE oauth_grants DROP COLUMN restrictions;
ALTER TABLE api_tokens DROP COLUMN restrictions;
