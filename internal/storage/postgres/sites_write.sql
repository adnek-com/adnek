-- name: UpdateSite :one
UPDATE sites SET name = sqlc.arg(name), domain = sqlc.arg(domain), timezone = sqlc.arg(timezone), currency = sqlc.arg(currency),
    visitor_log_enabled = sqlc.arg(visitor_log_enabled), features = sqlc.arg(features)::text[],
    tracking_host = nullif(sqlc.arg(tracking_host)::text, ''), tracking_host_strict = sqlc.arg(tracking_host_strict),
    cross_site = sqlc.arg(cross_site), heatmap_sample = sqlc.arg(heatmap_sample)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, kind, features, cross_site, all_sites, heatmap_sample;

-- name: DeleteSite :execrows
DELETE FROM sites WHERE org_id = $1 AND id = $2;

-- Site trash (00118): a trashed site is hidden everywhere until it is restored or purged.
-- name: TrashSite :execrows
UPDATE sites SET deleted_at = now() WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL AND NOT all_sites;

-- name: RestoreSite :execrows
UPDATE sites SET deleted_at = NULL WHERE org_id = $1 AND id = $2 AND deleted_at IS NOT NULL;

-- name: TrashedSites :many
SELECT id, org_id, name, domain, kind, deleted_at::timestamptz AS deleted_at FROM sites
WHERE org_id = $1 AND deleted_at IS NOT NULL ORDER BY deleted_at DESC, id;

-- TrashedSiteIDs lists every trashed site (the collector drops their events with reason site_deleted).
-- name: TrashedSiteIDs :many
SELECT id, org_id FROM sites WHERE deleted_at IS NOT NULL ORDER BY id;

-- PurgeTrashedSites deletes the sites trashed before cutoff; the pending_site_deletions trigger queues their events.
-- name: PurgeTrashedSites :many
DELETE FROM sites WHERE deleted_at < sqlc.arg(cutoff)::timestamptz RETURNING id, org_id, name;
