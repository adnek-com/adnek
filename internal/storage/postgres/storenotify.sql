-- App store notification endpoints and processed notifications (00124, internal/storenotify). API queries are
-- scoped by org_id; the endpoint lookup by token runs with system scope.

-- name: ListStoreEndpoints :many
SELECT store, enabled, service_account, created_at, last_received_at
FROM store_endpoints WHERE org_id = $1 AND site_id = $2 ORDER BY store;

-- name: PutStoreEndpoint :one
-- Creates the endpoint, or replaces its token (hash) and settings.
INSERT INTO store_endpoints (org_id, site_id, store, hash, enabled, service_account)
SELECT s.org_id, s.id, sqlc.arg(store), sqlc.arg(hash), sqlc.arg(enabled), sqlc.arg(service_account)
FROM sites s WHERE s.org_id = sqlc.arg(org_id) AND s.id = sqlc.arg(site_id) AND s.kind = 'app'
ON CONFLICT (site_id, store) DO UPDATE SET hash = EXCLUDED.hash, enabled = EXCLUDED.enabled,
    service_account = EXCLUDED.service_account
RETURNING store, enabled, service_account, created_at, last_received_at;

-- name: UpdateStoreEndpoint :one
UPDATE store_endpoints SET enabled = sqlc.arg(enabled), service_account = sqlc.arg(service_account)
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id) AND store = sqlc.arg(store)
RETURNING store, enabled, service_account, created_at, last_received_at;

-- name: DeleteStoreEndpoint :execrows
DELETE FROM store_endpoints WHERE org_id = $1 AND site_id = $2 AND store = $3;

-- name: StoreEndpointByHash :one
SELECT org_id, site_id, enabled, service_account FROM store_endpoints WHERE store = $1 AND hash = $2;

-- name: TouchStoreEndpoint :exec
UPDATE store_endpoints SET last_received_at = $3 WHERE site_id = $1 AND store = $2;

-- name: PruneStoreNotifications :exec
DELETE FROM store_notifications
WHERE received_at < now() - interval '30 days' AND (NOT trial OR received_at < now() - interval '400 days');

-- name: RememberStoreNotification :execrows
INSERT INTO store_notifications (org_id, site_id, store, key, trial)
SELECT s.org_id, s.id, sqlc.arg(store), sqlc.arg(key), sqlc.arg(trial) FROM sites s WHERE s.id = sqlc.arg(site_id)
ON CONFLICT DO NOTHING;

-- name: SeenStoreNotification :one
SELECT EXISTS (SELECT 1 FROM store_notifications WHERE site_id = $1 AND store = $2 AND key = $3);

-- name: ForgetStoreNotification :execrows
DELETE FROM store_notifications WHERE site_id = $1 AND store = $2 AND key = $3;
