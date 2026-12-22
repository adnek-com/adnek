-- OAuth authorization server.

-- name: OAuthClientByID :one
SELECT client_id, registration, name, client_uri, logo_uri, redirect_uris, auth_method, metadata, metadata_expires_at,
       created_at, disabled_at
FROM oauth_clients WHERE client_id = $1;

-- name: SaveCIMDClient :exec
INSERT INTO oauth_clients (client_id, registration, name, client_uri, logo_uri, redirect_uris, metadata, metadata_expires_at, auth_method)
VALUES ($1, 'cimd', $2, sqlc.narg(client_uri), sqlc.narg(logo_uri), $3, $4, $5, sqlc.arg(auth_method))
ON CONFLICT (client_id) DO UPDATE SET name = EXCLUDED.name, client_uri = EXCLUDED.client_uri, logo_uri = EXCLUDED.logo_uri,
    redirect_uris = EXCLUDED.redirect_uris, metadata = EXCLUDED.metadata, metadata_expires_at = EXCLUDED.metadata_expires_at,
    auth_method = EXCLUDED.auth_method
WHERE oauth_clients.registration = 'cimd';

-- name: CreateOAuthClient :exec
INSERT INTO oauth_clients (client_id, registration, name, client_uri, logo_uri, redirect_uris, metadata)
VALUES ($1, $2, $3, sqlc.narg(client_uri), sqlc.narg(logo_uri), $4, $5);

-- name: CreateOAuthCode :exec
INSERT INTO oauth_codes (code_hash, client_id, user_id, org_id, redirect_uri, code_challenge, resource, scopes, site_ids,
                         refresh_days, expires_at, restrictions, aal_from_idp)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- OAuthCodeOrg is the org of a code, in any org, 0 if unknown (adnek_oauth_code_org, migration 00047);
-- OAuthCodeByHash then reads the code scoped to that org.
-- name: OAuthCodeOrg :one
SELECT COALESCE(adnek_oauth_code_org(sqlc.arg(code_hash)::bytea), 0)::integer AS org_id;

-- name: OAuthCodeByHash :one
SELECT code_hash, client_id, user_id, org_id, redirect_uri, code_challenge, resource, scopes, site_ids, refresh_days,
       expires_at, used_at, grant_id, restrictions, aal_from_idp
FROM oauth_codes WHERE code_hash = $1;

-- name: UseOAuthCode :execrows
UPDATE oauth_codes SET used_at = now() WHERE code_hash = $1 AND used_at IS NULL;

-- name: SetOAuthCodeGrant :exec
UPDATE oauth_codes SET grant_id = $2 WHERE code_hash = $1;

-- name: CreateOAuthGrant :one
INSERT INTO oauth_grants (org_id, user_id, client_id, resource, scopes, site_ids, refresh_days, expires_at, restrictions,
                          aal_from_idp)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING id, created_at;

-- name: TouchOAuthClient :exec
UPDATE oauth_clients SET last_used_at = now() WHERE client_id = $1;

-- name: InsertOAuthToken :exec
INSERT INTO oauth_tokens (token_hash, grant_id, kind, expires_at, scopes) VALUES ($1, $2, $3, $4, sqlc.narg(scopes)::text[]);

-- OAuthTokenOrg is the org of a token's grant, in any org, 0 if unknown (adnek_oauth_token_org, migration 00046);
-- OAuthTokenByHash then reads the token scoped to that org.
-- name: OAuthTokenOrg :one
SELECT COALESCE(adnek_oauth_token_org(sqlc.arg(token_hash)::bytea), 0)::integer AS org_id;

-- scopes: the token's own (an access token narrowed on refresh), else the grant's.
-- name: OAuthTokenByHash :one
SELECT t.token_hash, t.grant_id, t.kind, t.expires_at, t.used_at,
       g.org_id, g.user_id, g.client_id, g.resource, COALESCE(t.scopes, g.scopes)::text[] AS scopes, g.site_ids, g.refresh_days, g.created_at, g.last_used_at,
       g.expires_at AS grant_expires_at, g.revoked_at, g.restrictions, g.aal_from_idp
FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id
WHERE t.token_hash = $1;

-- OAuthGrantByID reads a grant of the scoped org: an approved MCP change loads the current rights of the grant that
-- asked for it.
-- name: OAuthGrantByID :one
SELECT id, org_id, user_id, client_id, resource, scopes, site_ids, refresh_days, created_at, last_used_at, expires_at,
       revoked_at, restrictions, aal_from_idp
FROM oauth_grants WHERE id = $1;

-- name: UseOAuthToken :execrows
UPDATE oauth_tokens SET used_at = now() WHERE token_hash = $1 AND used_at IS NULL;

-- name: RevokeOAuthGrant :execrows
UPDATE oauth_grants SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: TouchOAuthGrant :exec
UPDATE oauth_grants SET last_used_at = now()
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: DeleteExpiredOAuthCodes :exec
DELETE FROM oauth_codes WHERE expires_at < $1;

-- name: DeleteExpiredOAuthTokens :exec
DELETE FROM oauth_tokens WHERE expires_at < $1;

-- name: DeleteEndedOAuthGrants :exec
DELETE FROM oauth_grants WHERE expires_at < $1 OR revoked_at < $1 - interval '30 days';

-- name: DeleteUnusedDCRClients :exec
DELETE FROM oauth_clients c
WHERE c.registration = 'dcr' AND coalesce(c.last_used_at, c.created_at) < $1
  AND NOT EXISTS (SELECT 1 FROM oauth_grants g WHERE g.client_id = c.client_id AND g.revoked_at IS NULL AND g.expires_at > now());

-- name: OAuthOrgs :many
SELECT o.id, o.name, coalesce(p.mcp_client_policy, 'any_https')::text AS client_policy,
       coalesce(p.mcp_client_allowlist, '{}')::text[] AS client_allowlist
FROM orgs o LEFT JOIN org_policies p ON p.org_id = o.id
WHERE o.id = ANY(@ids::int[])
ORDER BY o.id;

-- name: RevokeOAuthGrantsSince :exec
UPDATE oauth_grants SET revoked_at = now() WHERE user_id = $1 AND created_at >= sqlc.arg(since) AND revoked_at IS NULL;

-- name: ListUserOAuthGrants :many
SELECT g.id, g.org_id, o.name AS org_name, g.client_id, c.name AS client_name, c.registration, c.logo_uri, g.resource,
       g.scopes, g.site_ids, g.created_at, g.last_used_at, g.expires_at, g.restrictions
FROM oauth_grants g JOIN oauth_clients c ON c.client_id = g.client_id JOIN orgs o ON o.id = g.org_id
WHERE g.user_id = $1 AND g.revoked_at IS NULL AND g.expires_at > now()
ORDER BY g.id;

-- name: RevokeUserOAuthGrant :execrows
UPDATE oauth_grants SET revoked_at = now() WHERE user_id = $1 AND id = $2 AND revoked_at IS NULL;

-- name: SetUserOAuthGrantRestrictions :execrows
UPDATE oauth_grants SET restrictions = $3 WHERE user_id = $1 AND id = $2 AND revoked_at IS NULL AND expires_at > now();

-- ListOrgOAuthGrants lists the org's active OAuth grants with the user who granted them (Settings › AI access).
-- name: ListOrgOAuthGrants :many
SELECT g.id, g.user_id, u.email AS user_email, u.name AS user_name, g.client_id, c.name AS client_name, c.registration,
       c.logo_uri, g.resource, g.scopes, g.site_ids, g.created_at, g.last_used_at, g.expires_at, g.restrictions
FROM oauth_grants g JOIN oauth_clients c ON c.client_id = g.client_id JOIN users u ON u.id = g.user_id
WHERE g.org_id = $1 AND g.revoked_at IS NULL AND g.expires_at > now()
ORDER BY g.id;

-- name: RevokeOrgOAuthGrant :execrows
UPDATE oauth_grants SET revoked_at = now() WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL;

-- RevokeOrgOAuthGrants revokes the org's grants for one resource ("Revoke all AI access": the MCP resource only).
-- name: RevokeOrgOAuthGrants :execrows
UPDATE oauth_grants SET revoked_at = now() WHERE org_id = $1 AND resource = $2 AND revoked_at IS NULL;
