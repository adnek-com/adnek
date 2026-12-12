-- Tracking extension queries: custom dimensions and site search parameters.
-- Every query is scoped by org_id.

-- name: ListCustomDimensionsBySite :many
SELECT id, org_id, site_id, name, key, scope, description, active, created_at, updated_at
FROM custom_dimensions WHERE org_id = $1 AND site_id = $2 ORDER BY active DESC, name, id;

-- name: GetCustomDimension :one
SELECT id, org_id, site_id, name, key, scope, description, active, created_at, updated_at
FROM custom_dimensions WHERE org_id = $1 AND site_id = $2 AND id = $3;

-- CreateCustomDimension inserts only when the site belongs to the org (no row = not found).
-- name: CreateCustomDimension :one
INSERT INTO custom_dimensions (org_id, site_id, name, key, scope, description, active)
SELECT s.org_id, s.id, sqlc.arg(name), sqlc.arg(key), sqlc.arg(scope), sqlc.arg(description), sqlc.arg(active)
FROM sites s WHERE s.org_id = sqlc.arg(org_id) AND s.id = sqlc.arg(site_id)
RETURNING id, org_id, site_id, name, key, scope, description, active, created_at, updated_at;

-- name: UpdateCustomDimension :one
UPDATE custom_dimensions SET name = sqlc.arg(name), key = sqlc.arg(key), scope = sqlc.arg(scope),
    description = sqlc.arg(description), active = sqlc.arg(active), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id) AND id = sqlc.arg(id)
RETURNING id, org_id, site_id, name, key, scope, description, active, created_at, updated_at;

-- name: DeleteCustomDimension :execrows
DELETE FROM custom_dimensions WHERE org_id = $1 AND site_id = $2 AND id = $3;

-- name: GetSiteSearchParams :one
SELECT search_params FROM sites WHERE org_id = $1 AND id = $2;

-- name: UpdateSiteSearchParams :one
UPDATE sites SET search_params = sqlc.arg(search_params) WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING search_params;
