-- Privacy and retention queries (kept apart from queries.sql). API queries are scoped by org_id.

-- name: ListSitePrivacy :many
SELECT id, retention_months, respect_dnt, store_ip_none, excluded_ips, excluded_user_agents, excluded_query_params,
    allowed_hosts, consent_mode, location_detail, cross_domain_linking, user_id_enabled, search_params, referral_exclusions,
    recording_sample_rate, recording_unmask_text, accept_without_key, url_rules
FROM sites;

-- name: GetSitePrivacy :one
SELECT retention_months, respect_dnt, store_ip_none, excluded_ips, excluded_user_agents, excluded_query_params,
    retention_ran_at, allowed_hosts, consent_mode, location_detail, cross_domain_linking, user_id_enabled, referral_exclusions,
    recording_sample_rate, recording_unmask_text, accept_without_key, url_rules
FROM sites WHERE org_id = $1 AND id = $2;

-- name: UpdateSitePrivacy :one
UPDATE sites SET retention_months = sqlc.arg(retention_months), respect_dnt = sqlc.arg(respect_dnt),
    store_ip_none = sqlc.arg(store_ip_none), excluded_ips = sqlc.arg(excluded_ips),
    excluded_user_agents = sqlc.arg(excluded_user_agents), excluded_query_params = sqlc.arg(excluded_query_params),
    allowed_hosts = sqlc.arg(allowed_hosts), consent_mode = sqlc.arg(consent_mode),
    location_detail = sqlc.arg(location_detail), cross_domain_linking = sqlc.arg(cross_domain_linking),
    user_id_enabled = sqlc.arg(user_id_enabled), referral_exclusions = sqlc.arg(referral_exclusions),
    recording_sample_rate = sqlc.arg(recording_sample_rate), recording_unmask_text = sqlc.arg(recording_unmask_text),
    accept_without_key = sqlc.arg(accept_without_key), url_rules = sqlc.arg(url_rules)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING retention_months, respect_dnt, store_ip_none, excluded_ips, excluded_user_agents, excluded_query_params,
    retention_ran_at, allowed_hosts, consent_mode, location_detail, cross_domain_linking, user_id_enabled, referral_exclusions,
    recording_sample_rate, recording_unmask_text, accept_without_key, url_rules;

-- RetentionDue lists the websites and apps (groups store no events) with a retention period whose job has not
-- finished since day_start.
-- name: RetentionDue :many
SELECT id, org_id, retention_months FROM sites
WHERE retention_months > 0 AND kind <> 'group' AND (retention_ran_at IS NULL OR retention_ran_at < sqlc.arg(day_start))
ORDER BY id;

-- name: MarkRetentionRan :exec
UPDATE sites SET retention_ran_at = $2 WHERE id = $1;

-- name: PendingSiteDeletions :many
-- Deleted sites whose ClickHouse rows still have to go (SEC-06), oldest first.
SELECT org_id, site_id FROM pending_site_deletions ORDER BY requested_at, site_id LIMIT 100;

-- name: FinishSiteDeletion :exec
DELETE FROM pending_site_deletions WHERE org_id = $1 AND site_id = $2;

-- name: FailSiteDeletion :exec
UPDATE pending_site_deletions SET attempts = attempts + 1, last_error = $3 WHERE org_id = $1 AND site_id = $2;

-- name: QueueOrphanSite :execrows
-- Queues a site that has ClickHouse rows but no Postgres row, if Postgres handed out its id (deleted, not foreign).
INSERT INTO pending_site_deletions (org_id, site_id)
SELECT sqlc.arg(org_id)::integer, sqlc.arg(site_id)::integer
WHERE NOT EXISTS (SELECT 1 FROM sites WHERE id = sqlc.arg(site_id)::integer)
  AND sqlc.arg(site_id)::integer <= COALESCE(pg_sequence_last_value('sites_id_seq'::regclass), 0)
ON CONFLICT DO NOTHING;
