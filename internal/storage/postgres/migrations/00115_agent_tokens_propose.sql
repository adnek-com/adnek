-- +goose Up
-- Agent tokens without a write mode propose (MCP concept §6.3). Tokens created before 00108 kept '{}', which read as
-- direct, so an agent could confirm its own T1 changes. iam also applies the default when it reads a token; this makes
-- the stored value say so too. Only fills an empty write mode; an explicit one stays.
UPDATE api_tokens SET restrictions = restrictions || '{"write_mode": "propose"}'
WHERE COALESCE(restrictions ->> 'write_mode', '') = ''
  AND service_account_id IN (SELECT id FROM service_accounts WHERE kind = 'agent');

-- +goose Down
-- Nothing to undo: propose is the default these tokens get anyway.
SELECT 1;
