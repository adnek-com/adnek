-- name: UpdateSite :one
UPDATE sites SET name = sqlc.arg(name), domain = sqlc.arg(domain), timezone = sqlc.arg(timezone), currency = sqlc.arg(currency),
    visitor_log_enabled = sqlc.arg(visitor_log_enabled), features = sqlc.arg(features)::text[],
    tracking_host = nullif(sqlc.arg(tracking_host)::text, ''), tracking_host_strict = sqlc.arg(tracking_host_strict),
    cross_site = sqlc.arg(cross_site), heatmap_sample = sqlc.arg(heatmap_sample)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING id, org_id, name, domain, timezone, currency, visitor_log_enabled, coalesce(tracking_host, '')::text AS tracking_host, tracking_host_strict, tracking_host_verified, kind, features, cross_site, all_sites, heatmap_sample;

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

-- Tracking host claims (00137): a site's tracking host is served once its org proved the host by DNS TXT.
-- name: TrackingHostClaim :one
SELECT token, verified_at FROM tracking_host_claims WHERE org_id = $1 AND host = $2;

-- VerifyTrackingHost marks the claim verified (idempotent) and returns the number of claims found (0: none). The
-- unique index tracking_host_claims_verified_key refuses a host another org verified first. FlagVerifiedSites follows
-- in the same transaction as its own statement, so it sees a site saved while the claim was being verified (the site
-- trigger waits on the claim row, migration 00138).
-- name: VerifyTrackingHost :execrows
UPDATE tracking_host_claims SET verified_at = coalesce(verified_at, now()), checked_at = now()
WHERE org_id = sqlc.arg(org_id) AND host = sqlc.arg(host);

-- name: FlagVerifiedSites :exec
UPDATE sites SET tracking_host_verified = true
WHERE org_id = sqlc.arg(org_id) AND tracking_host = sqlc.arg(host) AND NOT tracking_host_verified;

-- name: TrackingHostChecked :exec
UPDATE tracking_host_claims SET checked_at = now() WHERE org_id = $1 AND host = $2;

-- PendingTrackingHosts are the claims the background check looks up next, across orgs (system scope): pending for at
-- most 7 days and not checked in the last 10 minutes, the least recently checked first.
-- name: PendingTrackingHosts :many
SELECT org_id, host, token FROM tracking_host_claims
WHERE verified_at IS NULL AND created_at > now() - interval '7 days'
    AND (checked_at IS NULL OR checked_at < now() - interval '10 minutes')
ORDER BY checked_at NULLS FIRST, created_at LIMIT $1;
