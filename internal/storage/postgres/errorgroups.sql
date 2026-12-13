-- name: ListErrorGroupStates :many
SELECT * FROM error_groups WHERE org_id = $1 AND site_id = $2 ORDER BY fingerprint;

-- name: UpsertErrorGroupState :one
INSERT INTO error_groups (org_id, site_id, fingerprint, state, resolved_in_release, ignored_until, ignore_count, ignore_base,
    note, updated_by, updated_at)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(fingerprint), sqlc.arg(state), sqlc.arg(resolved_in_release),
    sqlc.narg(ignored_until), sqlc.arg(ignore_count), sqlc.arg(ignore_base), sqlc.arg(note), sqlc.narg(updated_by), now())
ON CONFLICT (org_id, site_id, fingerprint) DO UPDATE SET state = EXCLUDED.state,
    resolved_in_release = EXCLUDED.resolved_in_release, ignored_until = EXCLUDED.ignored_until,
    ignore_count = EXCLUDED.ignore_count, ignore_base = EXCLUDED.ignore_base, note = EXCLUDED.note,
    updated_by = EXCLUDED.updated_by, updated_at = now()
RETURNING *;
