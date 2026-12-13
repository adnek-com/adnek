-- Publishable keys (00100) and the collector's ingest credentials. API queries are scoped by org_id.

-- name: ListSiteKeys :many
SELECT id, name, last4, allowed_origins, COALESCE(created_by, 0)::bigint AS created_by, created_at, last_used_at, revoked_at
FROM site_keys WHERE org_id = $1 AND site_id = $2
ORDER BY revoked_at IS NOT NULL, id;

-- name: CreateSiteKey :one
INSERT INTO site_keys (org_id, site_id, name, hash, last4, allowed_origins, created_by)
SELECT s.org_id, s.id, sqlc.arg(name), sqlc.arg(hash), sqlc.arg(last4), sqlc.arg(allowed_origins)::text[], sqlc.narg(created_by)
FROM sites s WHERE s.org_id = sqlc.arg(org_id) AND s.id = sqlc.arg(site_id) AND s.kind <> 'group'
RETURNING id, name, last4, allowed_origins, COALESCE(created_by, 0)::bigint AS created_by, created_at, last_used_at, revoked_at;

-- name: UpdateSiteKey :one
UPDATE site_keys SET name = sqlc.arg(name), allowed_origins = sqlc.arg(allowed_origins)::text[]
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id) AND id = sqlc.arg(id) AND revoked_at IS NULL
RETURNING id, name, last4, allowed_origins, COALESCE(created_by, 0)::bigint AS created_by, created_at, last_used_at, revoked_at;

-- name: RevokeSiteKey :execrows
UPDATE site_keys SET revoked_at = now() WHERE org_id = $1 AND site_id = $2 AND id = $3 AND revoked_at IS NULL;

-- name: ActiveSiteKeys :many
-- Every org's active keys for the collector's registry (system scope).
SELECT id, org_id, site_id, hash, allowed_origins FROM site_keys WHERE revoked_at IS NULL;

-- name: TouchSiteKeys :exec
UPDATE site_keys SET last_used_at = now()
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND revoked_at IS NULL AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: IngestTokens :many
-- Unrevoked, unexpired service tokens (and unmigrated legacy ones) whose scopes hold ingest:write (only that scope
-- implies it; legacy: ingest or admin), with owner state. iam.Service.IngestTokens decides per site.
SELECT t.id, t.org_id, t.kind, COALESCE(t.service_account_id, 0)::bigint AS service_account_id, t.token_hash, t.scopes,
       t.scopes_v2, t.site_ids, t.expires_at,
       (t.service_account_id IS NULL OR (sa.disabled_at IS NULL AND (sa.expires_at IS NULL OR sa.expires_at > now())))::boolean AS owner_active
FROM api_tokens t
LEFT JOIN service_accounts sa ON sa.id = t.service_account_id
WHERE t.kind = 'service' AND t.user_id IS NULL AND t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > now())
  AND ('ingest:write' = ANY(t.scopes_v2) OR (t.scopes_v2 IS NULL AND t.scopes && '{ingest,admin}'::text[]));

-- name: TouchTokens :exec
UPDATE api_tokens SET last_used_at = now()
WHERE id = ANY(sqlc.arg(ids)::bigint[]) AND revoked_at IS NULL AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');
