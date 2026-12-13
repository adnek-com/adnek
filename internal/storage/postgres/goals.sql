-- Goal and calculated metric queries (kept apart from queries.sql). Every query is scoped by org_id.

-- name: ListGoalsByOrg :many
SELECT id, org_id, site_id, name, match_type, match_value, value, archived, created_at, updated_at, conditions, value_mode
FROM goals WHERE org_id = $1 ORDER BY site_id, id;

-- name: ListGoalsBySite :many
SELECT id, org_id, site_id, name, match_type, match_value, value, archived, created_at, updated_at, conditions, value_mode
FROM goals WHERE org_id = $1 AND site_id = $2 ORDER BY archived, name, id;

-- name: GetGoal :one
SELECT id, org_id, site_id, name, match_type, match_value, value, archived, created_at, updated_at, conditions, value_mode
FROM goals WHERE org_id = $1 AND site_id = $2 AND id = $3;

-- CreateGoal inserts only when the site belongs to the org (no row = not found).
-- name: CreateGoal :one
INSERT INTO goals (org_id, site_id, name, match_type, match_value, value, conditions, value_mode)
SELECT s.org_id, s.id, sqlc.arg(name), sqlc.arg(match_type), sqlc.arg(match_value), sqlc.narg(value),
    sqlc.arg(conditions), sqlc.arg(value_mode)
FROM sites s WHERE s.org_id = sqlc.arg(org_id) AND s.id = sqlc.arg(site_id)
RETURNING id, org_id, site_id, name, match_type, match_value, value, archived, created_at, updated_at, conditions, value_mode;

-- name: UpdateGoal :one
UPDATE goals SET name = sqlc.arg(name), match_type = sqlc.arg(match_type), match_value = sqlc.arg(match_value),
    value = sqlc.narg(value), archived = sqlc.arg(archived), conditions = sqlc.arg(conditions),
    value_mode = sqlc.arg(value_mode), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id) AND id = sqlc.arg(id)
RETURNING id, org_id, site_id, name, match_type, match_value, value, archived, created_at, updated_at, conditions, value_mode;

-- name: DeleteGoal :execrows
DELETE FROM goals WHERE org_id = $1 AND site_id = $2 AND id = $3;

-- name: ListCalculatedMetrics :many
SELECT * FROM calculated_metrics WHERE org_id = $1 ORDER BY lower(name), id;

-- name: GetCalculatedMetric :one
SELECT * FROM calculated_metrics WHERE org_id = $1 AND id = $2;

-- name: CreateCalculatedMetric :one
INSERT INTO calculated_metrics (org_id, name, op, metric_a, metric_b, format)
VALUES (sqlc.arg(org_id), sqlc.arg(name), sqlc.arg(op), sqlc.arg(metric_a), sqlc.arg(metric_b), sqlc.arg(format))
RETURNING *;

-- name: UpdateCalculatedMetric :one
UPDATE calculated_metrics SET name = sqlc.arg(name), op = sqlc.arg(op), metric_a = sqlc.arg(metric_a),
    metric_b = sqlc.arg(metric_b), format = sqlc.arg(format), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteCalculatedMetric :execrows
DELETE FROM calculated_metrics WHERE org_id = $1 AND id = $2;

-- name: GetChannelRules :one
SELECT rules FROM channel_rules WHERE org_id = $1;

-- name: SetChannelRules :exec
INSERT INTO channel_rules (org_id, rules) VALUES ($1, $2)
ON CONFLICT (org_id) DO UPDATE SET rules = EXCLUDED.rules, updated_at = now();
