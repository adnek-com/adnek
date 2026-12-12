-- name: UpdateSite :one
UPDATE sites SET name = sqlc.arg(name), domain = sqlc.arg(domain), timezone = sqlc.arg(timezone), currency = sqlc.arg(currency),
    visitor_log_enabled = sqlc.arg(visitor_log_enabled), profile = sqlc.arg(profile), modules = sqlc.arg(modules)::text[],
    tracking_host = nullif(sqlc.arg(tracking_host)::text, ''), tracking_host_strict = sqlc.arg(tracking_host_strict)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, profile, modules;

-- name: DeleteSite :execrows
DELETE FROM sites WHERE org_id = $1 AND id = $2;
