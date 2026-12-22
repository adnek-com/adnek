-- Saved segment queries. Every query is scoped by org_id, except GetSegment: callers authorize on its org_id.

-- ListSegments returns the segments of one site (and the org's all-sites ones) that are shared or the caller's own.
-- name: ListSegments :many
SELECT * FROM segments
WHERE org_id = sqlc.arg(org_id) AND (site_id = sqlc.arg(site_id) OR site_id IS NULL)
  AND (visibility = 'org' OR created_by_user_id = sqlc.narg(user_id)
       OR created_by_service_account_id = sqlc.narg(service_account_id))
ORDER BY lower(name), id;

-- name: GetSegment :one
SELECT * FROM segments WHERE id = $1 AND org_id = $2;

-- name: CreateSegment :one
INSERT INTO segments (org_id, site_id, name, description, filter, visibility, created_by_user_id, created_by_service_account_id)
VALUES (sqlc.arg(org_id), sqlc.narg(site_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(filter), sqlc.arg(visibility),
        sqlc.narg(user_id), sqlc.narg(service_account_id))
RETURNING *;

-- name: UpdateSegment :one
UPDATE segments SET name = sqlc.arg(name), description = sqlc.arg(description), filter = sqlc.arg(filter),
    visibility = sqlc.arg(visibility), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteSegment :execrows
DELETE FROM segments WHERE org_id = $1 AND id = $2;
