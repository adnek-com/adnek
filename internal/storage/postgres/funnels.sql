-- Funnel queries. Every query is scoped by org_id and site_id.

-- name: ListFunnelsBySite :many
SELECT * FROM funnels WHERE org_id = $1 AND site_id = $2 ORDER BY archived, lower(name), id;

-- name: GetFunnel :one
SELECT * FROM funnels WHERE org_id = $1 AND site_id = $2 AND id = $3;

-- name: CreateFunnel :one
INSERT INTO funnels (org_id, site_id, name, steps, window_seconds, mode, strict_order)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(name), sqlc.arg(steps), sqlc.arg(window_seconds), sqlc.arg(mode),
        sqlc.arg(strict_order))
RETURNING *;

-- name: UpdateFunnel :one
UPDATE funnels SET name = sqlc.arg(name), steps = sqlc.arg(steps), window_seconds = sqlc.arg(window_seconds),
    mode = sqlc.arg(mode), strict_order = sqlc.arg(strict_order), archived = sqlc.arg(archived), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteFunnel :execrows
DELETE FROM funnels WHERE org_id = $1 AND site_id = $2 AND id = $3;
