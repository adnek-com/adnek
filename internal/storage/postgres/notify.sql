-- Alerts, scheduled reports, notification channels and the delivery outbox (internal/notify). Every query is
-- scoped by org_id, except the job's cross-org scans (EnabledAlerts, EnabledReports, PendingDeliveries, Prune).

-- name: ListChannels :many
SELECT * FROM notification_channels WHERE org_id = $1 ORDER BY lower(name), id;

-- name: GetChannel :one
SELECT * FROM notification_channels WHERE org_id = $1 AND id = $2;

-- name: CreateChannel :one
INSERT INTO notification_channels (org_id, name, kind, url_host, url_sealed, secret_sealed, created_by_user_id, language)
VALUES (sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(url_host), sqlc.arg(url_sealed), sqlc.narg(secret_sealed),
        sqlc.narg(created_by_user_id), sqlc.arg(language))
RETURNING *;

-- name: UpdateChannel :one
UPDATE notification_channels SET name = sqlc.arg(name), url_host = sqlc.arg(url_host), url_sealed = sqlc.arg(url_sealed),
    secret_sealed = sqlc.narg(secret_sealed), language = sqlc.arg(language), verified_at = sqlc.narg(verified_at), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- VerifyChannel sets only verified_at, and only while the URL is still the one that was tested.
-- name: VerifyChannel :execrows
UPDATE notification_channels SET verified_at = sqlc.arg(verified_at)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND url_sealed = sqlc.arg(url_sealed);

-- name: DeleteChannel :execrows
DELETE FROM notification_channels WHERE org_id = $1 AND id = $2;

-- ChannelUsage counts the alerts of an org per channel id.
-- name: ChannelUsage :many
SELECT c.id::bigint AS channel_id, count(*)::bigint AS alerts
FROM alerts a, jsonb_array_elements_text(COALESCE(a.channels -> 'channel_ids', '[]')) AS c(id)
WHERE a.org_id = $1
GROUP BY c.id;

-- name: ListAlerts :many
SELECT * FROM alerts WHERE org_id = $1 AND site_id = $2 ORDER BY lower(name), id;

-- name: GetAlert :one
SELECT * FROM alerts WHERE org_id = $1 AND id = $2;

-- name: CreateAlert :one
INSERT INTO alerts (org_id, site_id, name, metric, filter, period, condition, threshold, baseline_weeks, min_change,
                    channels, enabled, created_by_user_id)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(name), sqlc.arg(metric), sqlc.arg(filter), sqlc.arg(period),
        sqlc.arg(condition), sqlc.arg(threshold), sqlc.arg(baseline_weeks), sqlc.arg(min_change), sqlc.arg(channels),
        sqlc.arg(enabled), sqlc.narg(created_by_user_id))
RETURNING *;

-- name: UpdateAlert :one
UPDATE alerts SET name = sqlc.arg(name), metric = sqlc.arg(metric), filter = sqlc.arg(filter), period = sqlc.arg(period),
    condition = sqlc.arg(condition), threshold = sqlc.arg(threshold), baseline_weeks = sqlc.arg(baseline_weeks),
    min_change = sqlc.arg(min_change), channels = sqlc.arg(channels),
    enabled = sqlc.arg(enabled), last_state = sqlc.arg(last_state), last_value = sqlc.narg(last_value),
    last_period = sqlc.narg(last_period), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteAlert :execrows
DELETE FROM alerts WHERE org_id = $1 AND id = $2;

-- EnabledAlerts skips the alerts of sites in the trash: they are not evaluated until the site is restored.
-- name: EnabledAlerts :many
SELECT * FROM alerts WHERE enabled
    AND NOT EXISTS (SELECT 1 FROM sites s WHERE s.id = alerts.site_id AND s.deleted_at IS NOT NULL)
ORDER BY org_id, id;

-- name: RecordAlert :execrows
UPDATE alerts SET last_state = sqlc.arg(last_state), last_value = sqlc.narg(last_value), last_period = sqlc.arg(last_period),
    last_fired_at = sqlc.narg(last_fired_at)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: ListReports :many
SELECT * FROM scheduled_reports WHERE org_id = $1 ORDER BY lower(name), id;

-- name: GetReport :one
SELECT * FROM scheduled_reports WHERE org_id = $1 AND id = $2;

-- name: CreateReport :one
INSERT INTO scheduled_reports (org_id, name, site_ids, sections, period, send_hour, timezone, csv, member_ids, enabled,
                               last_period, created_by_user_id, pdf)
VALUES (sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(site_ids), sqlc.arg(sections), sqlc.arg(period), sqlc.arg(send_hour),
        sqlc.arg(timezone), sqlc.arg(csv), sqlc.arg(member_ids), sqlc.arg(enabled), sqlc.narg(last_period),
        sqlc.narg(created_by_user_id), sqlc.arg(pdf))
RETURNING *;

-- name: UpdateReport :one
UPDATE scheduled_reports SET name = sqlc.arg(name), site_ids = sqlc.arg(site_ids), sections = sqlc.arg(sections),
    period = sqlc.arg(period), send_hour = sqlc.arg(send_hour), timezone = sqlc.arg(timezone), csv = sqlc.arg(csv),
    member_ids = sqlc.arg(member_ids), enabled = sqlc.arg(enabled), last_period = sqlc.narg(last_period), pdf = sqlc.arg(pdf),
    updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteReport :execrows
DELETE FROM scheduled_reports WHERE org_id = $1 AND id = $2;

-- name: EnabledReports :many
SELECT * FROM scheduled_reports WHERE enabled ORDER BY org_id, id;

-- name: RecordReport :execrows
UPDATE scheduled_reports SET last_period = sqlc.arg(last_period), last_sent_at = sqlc.arg(last_sent_at)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: InsertDelivery :exec
INSERT INTO notification_deliveries (org_id, alert_id, report_id, channel_id, event, kind, target, status, attempts,
                                     next_attempt_at, error, payload, sent_at, webhook_id, idempotency_key)
VALUES (sqlc.arg(org_id), sqlc.narg(alert_id), sqlc.narg(report_id), sqlc.narg(channel_id), sqlc.arg(event), sqlc.arg(kind),
        sqlc.arg(target), sqlc.arg(status), sqlc.arg(attempts), sqlc.narg(next_attempt_at), sqlc.arg(error),
        sqlc.narg(payload), sqlc.narg(sent_at), sqlc.narg(webhook_id), sqlc.narg(idempotency_key))
ON CONFLICT (webhook_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING;

-- Round robin over orgs: every org's oldest due row first, then every org's second, and so on, so one org's
-- backlog (a flood of event webhooks, a slow endpoint) cannot hold back the others.
-- Without the payload: a report's rows carry its attachments each; the job loads them one send at a time
-- (DeliveryPayload).
-- name: PendingDeliveries :many
SELECT d.id, d.org_id, d.alert_id, d.report_id, d.channel_id, d.event, d.kind, d.target, d.status, d.attempts,
       d.next_attempt_at, d.error, d.created_at, d.sent_at, d.webhook_id, d.idempotency_key
FROM notification_deliveries d
JOIN (SELECT p.id, row_number() OVER (PARTITION BY p.org_id ORDER BY p.next_attempt_at, p.id) AS rn
      FROM notification_deliveries p WHERE p.status = 'pending' AND p.next_attempt_at <= $1) r ON r.id = d.id
ORDER BY r.rn, d.next_attempt_at, d.id LIMIT $2;

-- name: DeliveryPayload :one
SELECT payload FROM notification_deliveries WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: FinishDelivery :exec
UPDATE notification_deliveries SET status = sqlc.arg(status), attempts = sqlc.arg(attempts),
    next_attempt_at = sqlc.narg(next_attempt_at), error = sqlc.arg(error), sent_at = sqlc.narg(sent_at),
    payload = CASE WHEN sqlc.arg(status)::text = 'pending' THEN payload END
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: ListDeliveries :many
SELECT id, org_id, alert_id, report_id, channel_id, event, kind, target, status, attempts, next_attempt_at, error,
       created_at, sent_at, webhook_id
FROM notification_deliveries
WHERE org_id = sqlc.arg(org_id)
  AND (sqlc.arg(alert_id)::bigint = 0 OR alert_id = sqlc.arg(alert_id))
  AND (sqlc.arg(report_id)::bigint = 0 OR report_id = sqlc.arg(report_id))
  AND (sqlc.arg(webhook_id)::bigint = 0 OR webhook_id = sqlc.arg(webhook_id))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- name: PruneDeliveries :execrows
DELETE FROM notification_deliveries WHERE created_at < $1 AND status <> 'pending';

-- Event webhooks.

-- name: ListEventWebhooks :many
SELECT * FROM event_webhooks WHERE org_id = $1 AND site_id = $2 ORDER BY id;

-- name: GetEventWebhook :one
SELECT * FROM event_webhooks WHERE org_id = $1 AND id = $2;

-- name: CreateEventWebhook :one
INSERT INTO event_webhooks (org_id, site_id, channel_id, events, goal_ids, enabled, created_by_user_id)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(channel_id), sqlc.arg(events), sqlc.arg(goal_ids), sqlc.arg(enabled),
        sqlc.narg(created_by_user_id))
RETURNING *;

-- name: UpdateEventWebhook :one
UPDATE event_webhooks SET channel_id = sqlc.arg(channel_id), events = sqlc.arg(events), goal_ids = sqlc.arg(goal_ids),
    enabled = sqlc.arg(enabled), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteEventWebhook :execrows
DELETE FROM event_webhooks WHERE org_id = $1 AND id = $2;

-- The ingest workers' cross-org scan: enabled webhooks with their channel.
-- name: ActiveEventWebhooks :many
SELECT w.*, c.kind AS channel_kind, c.name AS channel_name, c.language AS channel_language
FROM event_webhooks w JOIN notification_channels c ON c.id = w.channel_id AND c.org_id = w.org_id
WHERE w.enabled
ORDER BY w.org_id, w.id;

-- Database time, like created_at: the clocks of the workers do not matter.
-- name: EventDeliveryCounts :many
SELECT webhook_id::bigint AS webhook_id, count(*) AS n FROM notification_deliveries
WHERE webhook_id = ANY(sqlc.arg(webhook_ids)::bigint[]) AND created_at > now() - interval '1 hour'
  AND idempotency_key NOT LIKE 'cap:%'
GROUP BY webhook_id;

-- The (webhook, idempotency key) pairs among keys that are already queued or sent (error_group scans).
-- name: QueuedEventKeys :many
SELECT webhook_id::bigint AS webhook_id, idempotency_key::text AS idempotency_key FROM notification_deliveries
WHERE org_id = sqlc.arg(org_id) AND webhook_id = ANY(sqlc.arg(webhook_ids)::bigint[])
  AND idempotency_key = ANY(sqlc.arg(keys)::text[]);

-- A webhook's drop marker of one hour: attempts counts the dropped events; on update error is error_template with
-- "{n}" replaced by the new count.
-- name: RecordDroppedEvents :exec
INSERT INTO notification_deliveries (org_id, channel_id, event, kind, target, status, attempts, error, webhook_id,
                                     idempotency_key)
VALUES (sqlc.arg(org_id), sqlc.narg(channel_id), sqlc.arg(event), sqlc.arg(kind), sqlc.arg(target), 'failed',
        sqlc.arg(attempts), sqlc.arg(error), sqlc.arg(webhook_id),
        sqlc.arg(idempotency_key))
ON CONFLICT (webhook_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO UPDATE
SET attempts = LEAST(notification_deliveries.attempts + EXCLUDED.attempts, 32767),
    error = replace(sqlc.arg(error_template)::text, '{n}', LEAST(notification_deliveries.attempts + EXCLUDED.attempts, 32767)::text);
