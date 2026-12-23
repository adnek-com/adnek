-- name: CreateOrg :one
INSERT INTO orgs (name) VALUES ($1)
RETURNING id, name, created_at;

-- CreateSite also gives the automatic group (All websites and apps) the zone and currency of the org's first website or
-- app (the UPDATE sees the sites before the insert).
-- name: CreateSite :one
WITH s AS (
INSERT INTO sites (org_id, name, domain, timezone, currency, tracking_host, tracking_host_strict, kind, features)
VALUES (sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(domain), sqlc.arg(timezone), sqlc.arg(currency),
    nullif(sqlc.arg(tracking_host)::text, ''), sqlc.arg(tracking_host_strict),
    -- Callers that pass no kind or features (nil) get a website with the blog preset's features.
    coalesce(nullif(sqlc.arg(kind)::text, ''), 'website'), coalesce(sqlc.arg(features)::text[], '{behavior,internal_search,insights}'))
RETURNING *
), a AS (
UPDATE sites SET timezone = s.timezone, currency = s.currency FROM s
WHERE sites.org_id = s.org_id AND sites.all_sites AND s.kind <> 'group'
    AND NOT EXISTS (SELECT 1 FROM sites o WHERE o.org_id = s.org_id AND o.kind <> 'group')
)
SELECT id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, tracking_host_verified, kind, features, cross_site, all_sites, heatmap_sample FROM s;

-- name: ListSites :many
SELECT id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, tracking_host_verified, kind, features, cross_site, all_sites, heatmap_sample FROM sites WHERE deleted_at IS NULL ORDER BY id;

-- name: ListSitesByOrg :many
SELECT id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, tracking_host_verified, kind, features, cross_site, all_sites, heatmap_sample FROM sites WHERE org_id = $1 AND deleted_at IS NULL ORDER BY id;

-- SitesByIDs resolves sites to their orgs (the org always comes from the site), in any org: a pre-org lookup
-- (adnek_sites_by_ids, migration 00044).
-- name: SitesByIDs :many
SELECT id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, tracking_host_verified, kind, features, cross_site, all_sites, heatmap_sample FROM adnek_sites_by_ids(sqlc.arg(ids)::int[]) ORDER BY id;

-- name: GetOrg :one
SELECT id, name, created_at FROM orgs WHERE id = $1;

-- name: InsertDailySalt :exec
INSERT INTO daily_salts (day, salt) VALUES ($1, $2) ON CONFLICT (day) DO NOTHING;

-- name: GetDailySalt :one
SELECT salt FROM daily_salts WHERE day = $1;

-- name: DeleteDailySaltsBefore :exec
DELETE FROM daily_salts WHERE day < $1;

-- name: CreateAPIToken :one
INSERT INTO api_tokens (org_id, name, token_hash, scopes) VALUES ($1, $2, $3, $4)
RETURNING id, org_id, name, scopes, expires_at;

-- LookupAPIToken returns a valid (unexpired) token and bumps last_used_at at most once per minute,
-- so authenticated reads do not turn into one write per request.
-- name: LookupAPIToken :one
WITH t AS (
    SELECT a.id, a.org_id, a.name, a.scopes, a.expires_at, a.last_used_at FROM api_tokens a
    WHERE a.token_hash = sqlc.arg(token_hash) AND (a.expires_at IS NULL OR a.expires_at > now())
), touched AS (
    UPDATE api_tokens SET last_used_at = now()
    WHERE id IN (SELECT t.id FROM t WHERE t.last_used_at IS NULL OR t.last_used_at < now() - interval '1 minute')
)
SELECT t.id, t.org_id, t.name, t.scopes, t.expires_at FROM t;

-- name: RenameOrg :execrows
UPDATE orgs SET name = $2 WHERE id = $1;

-- DeleteOrg removes an org; sites, goals, memberships, grants, invitations, tokens and policies cascade.
-- name: DeleteOrg :execrows
DELETE FROM orgs WHERE id = $1;

-- ResourceOrg is the org of a resource addressed by id, in any org, 0 if unknown (adnek_resource_org, 00044).
-- name: ResourceOrg :one
SELECT COALESCE(adnek_resource_org(sqlc.arg(kind)::text, sqlc.arg(id)::bigint), 0)::integer AS org_id;
