-- Dashboard and share-link queries. Every query is scoped by org_id, except GetDashboard (callers authorize on its
-- org_id) and GetDashboardShareByToken (the public endpoint: the token hash is the credential).

-- ListDashboards returns the dashboards of one site (and the org's all-sites ones) that are shared or the caller's.
-- name: ListDashboards :many
SELECT * FROM dashboards
WHERE org_id = sqlc.arg(org_id) AND (site_id = sqlc.arg(site_id) OR site_id IS NULL)
  AND (visibility = 'org' OR created_by_user_id = sqlc.narg(user_id)
       OR created_by_service_account_id = sqlc.narg(service_account_id))
ORDER BY lower(name), id;

-- name: GetDashboard :one
SELECT * FROM dashboards WHERE id = $1;

-- name: CreateDashboard :one
INSERT INTO dashboards (org_id, site_id, name, layout, visibility, created_by_user_id, created_by_service_account_id)
VALUES (sqlc.arg(org_id), sqlc.narg(site_id), sqlc.arg(name), sqlc.arg(layout), sqlc.arg(visibility),
        sqlc.narg(user_id), sqlc.narg(service_account_id))
RETURNING *;

-- name: UpdateDashboard :one
UPDATE dashboards SET name = sqlc.arg(name), layout = sqlc.arg(layout), visibility = sqlc.arg(visibility), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteDashboard :execrows
DELETE FROM dashboards WHERE org_id = $1 AND id = $2;

-- ListDashboardShares returns the links of a dashboard that are not revoked (expired ones included).
-- name: ListDashboardShares :many
SELECT * FROM dashboard_shares
WHERE org_id = $1 AND dashboard_id = $2 AND revoked_at IS NULL
ORDER BY created_at DESC, id DESC;

-- CreateDashboardShare inserts a link only if the dashboard belongs to the org (else no row).
-- name: CreateDashboardShare :one
INSERT INTO dashboard_shares (org_id, dashboard_id, site_id, token_hash, token_hint, period, period_from, period_to,
                              compare, filter, embed_origins, created_by_user_id, created_by_service_account_id, expires_at)
SELECT d.org_id, d.id, sqlc.arg(site_id), sqlc.arg(token_hash), sqlc.arg(token_hint), sqlc.arg(period),
       sqlc.narg(period_from), sqlc.narg(period_to), sqlc.arg(compare), sqlc.arg(filter), sqlc.arg(embed_origins)::text[],
       sqlc.narg(user_id), sqlc.narg(service_account_id), sqlc.narg(expires_at)
FROM dashboards d WHERE d.org_id = sqlc.arg(org_id) AND d.id = sqlc.arg(dashboard_id)
RETURNING *;

-- name: RevokeDashboardShare :one
UPDATE dashboard_shares SET revoked_at = now()
WHERE org_id = $1 AND dashboard_id = $2 AND id = $3 AND revoked_at IS NULL
RETURNING *;

-- GetDashboardShareByToken returns an active link (not revoked, not expired) and marks it used. The public endpoint
-- caches its answer for 60 s, so this runs at most once a minute per link and process.
-- name: GetDashboardShareByToken :one
UPDATE dashboard_shares SET last_used_at = now()
WHERE token_hash = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())
RETURNING *;
