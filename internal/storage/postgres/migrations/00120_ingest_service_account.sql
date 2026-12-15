-- +goose Up
-- The service account that holds the ingest tokens of approved MCP requests (request_ingest_token) is marked, one per
-- org, instead of being found by its name: a person's account of that name is never taken for it, and concurrent first
-- approvals create one (EnsureIngestServiceAccount: this index plus an advisory lock). It is a Member with Site admin
-- on each site it got a token for, the lowest roles that hold ingest:write.
ALTER TABLE service_accounts ADD COLUMN ingest_tokens boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX service_accounts_ingest_key ON service_accounts (org_id) WHERE ingest_tokens;

-- The accounts approvals created before (develop builds, as Admin): the oldest per org is marked and gets Site admin
-- on the sites of its tokens, so a person can lower its role to Member without breaking them.
UPDATE service_accounts sa SET ingest_tokens = true FROM (
    SELECT DISTINCT ON (org_id) id FROM service_accounts
    WHERE kind = 'integration' AND name = 'Server-side tracking'
      AND description = 'Ingest tokens approved for AI clients (MCP request_ingest_token); each token is limited to ingest:write on one site.'
    ORDER BY org_id, id) c
WHERE sa.id = c.id;
INSERT INTO site_grants (org_id, site_id, service_account_id, role)
SELECT DISTINCT t.org_id, s.id, t.service_account_id, 'site_admin'
FROM api_tokens t
JOIN service_accounts sa ON sa.id = t.service_account_id AND sa.ingest_tokens
CROSS JOIN LATERAL unnest(t.site_ids) AS ids(id)
JOIN sites s ON s.org_id = t.org_id AND s.id = ids.id
WHERE t.revoked_at IS NULL
ON CONFLICT DO NOTHING;

-- +goose Down
DROP INDEX service_accounts_ingest_key;
ALTER TABLE service_accounts DROP COLUMN ingest_tokens;
