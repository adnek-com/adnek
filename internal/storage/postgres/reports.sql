-- Saved Explorer reports, annotations and groups. Every query is scoped by org_id, except
-- the Get* queries: callers authorize on the returned org_id.

-- name: ListCustomReports :many
SELECT * FROM custom_reports
WHERE org_id = sqlc.arg(org_id) AND site_id = sqlc.arg(site_id)
  AND (visibility = 'org' OR created_by_user_id = sqlc.narg(user_id)
       OR created_by_service_account_id = sqlc.narg(service_account_id))
ORDER BY lower(name), id;

-- name: GetCustomReport :one
SELECT * FROM custom_reports WHERE id = $1 AND org_id = $2;

-- name: CreateCustomReport :one
INSERT INTO custom_reports (org_id, site_id, name, description, definition, visibility, created_by_user_id, created_by_service_account_id)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(name), sqlc.arg(description), sqlc.arg(definition), sqlc.arg(visibility),
        sqlc.narg(user_id), sqlc.narg(service_account_id))
RETURNING *;

-- name: UpdateCustomReport :one
UPDATE custom_reports SET name = sqlc.arg(name), description = sqlc.arg(description), definition = sqlc.arg(definition),
    visibility = sqlc.arg(visibility), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id)
RETURNING *;

-- name: DeleteCustomReport :execrows
DELETE FROM custom_reports WHERE org_id = $1 AND id = $2;

-- ListAnnotations returns the annotations of some sites (a site, or a group and its members) that overlap
-- [from, to] and are shared or the caller's own, with their author's display name.
-- name: ListAnnotations :many
SELECT a.*, coalesce(nullif(u.name, ''), u.email, sa.name, '')::text AS author
FROM annotations a
LEFT JOIN users u ON u.id = a.created_by_user_id
LEFT JOIN service_accounts sa ON sa.id = a.created_by_service_account_id
WHERE a.org_id = sqlc.arg(org_id) AND a.site_id = ANY(sqlc.arg(site_ids)::int[])
  AND a.day <= sqlc.arg(to_day) AND coalesce(a.end_day, a.day) >= sqlc.arg(from_day)
  AND (a.visibility = 'org' OR a.created_by_user_id = sqlc.narg(user_id)
       OR a.created_by_service_account_id = sqlc.narg(service_account_id))
ORDER BY a.day, a.id
LIMIT 500;

-- name: GetAnnotation :one
SELECT a.*, coalesce(nullif(u.name, ''), u.email, sa.name, '')::text AS author
FROM annotations a
LEFT JOIN users u ON u.id = a.created_by_user_id
LEFT JOIN service_accounts sa ON sa.id = a.created_by_service_account_id
WHERE a.id = $1 AND a.org_id = $2;

-- name: CreateAnnotation :one
INSERT INTO annotations (org_id, site_id, day, end_day, note, visibility, created_by_user_id, created_by_service_account_id)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(day), sqlc.narg(end_day), sqlc.arg(note), sqlc.arg(visibility),
        sqlc.narg(user_id), sqlc.narg(service_account_id))
RETURNING id;

-- name: UpdateAnnotation :execrows
UPDATE annotations SET day = sqlc.arg(day), end_day = sqlc.narg(end_day), note = sqlc.arg(note),
    visibility = sqlc.arg(visibility), updated_at = now()
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: DeleteAnnotation :execrows
DELETE FROM annotations WHERE org_id = $1 AND id = $2;

-- Groups (kind group): the groups among ids (or of an org) with their members. The automatic group (all_sites) has
-- every website and app of its org, resolved here. Members in the trash are left out (they come back on restore).
-- name: GroupsByIDs :many
SELECT s.id, CASE WHEN s.all_sites
    THEN coalesce((SELECT array_agg(m.id ORDER BY m.id) FROM sites m WHERE m.org_id = s.org_id AND m.kind <> 'group' AND m.deleted_at IS NULL), '{}')
    ELSE coalesce(array_agg(r.site_id ORDER BY r.site_id) FILTER (WHERE m.id IS NOT NULL), '{}') END::int[] AS members
FROM sites s LEFT JOIN group_sites r ON r.group_id = s.id LEFT JOIN sites m ON m.id = r.site_id AND m.deleted_at IS NULL
WHERE s.id = ANY(sqlc.arg(ids)::int[]) AND s.kind = 'group'
GROUP BY s.id;

-- name: GroupsByOrg :many
SELECT s.id, CASE WHEN s.all_sites
    THEN coalesce((SELECT array_agg(m.id ORDER BY m.id) FROM sites m WHERE m.org_id = s.org_id AND m.kind <> 'group' AND m.deleted_at IS NULL), '{}')
    ELSE coalesce(array_agg(r.site_id ORDER BY r.site_id) FILTER (WHERE m.id IS NOT NULL), '{}') END::int[] AS members
FROM sites s LEFT JOIN group_sites r ON r.group_id = s.id LEFT JOIN sites m ON m.id = r.site_id AND m.deleted_at IS NULL
WHERE s.org_id = $1 AND s.kind = 'group'
GROUP BY s.id;

-- name: CreateGroupSite :one
INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site)
VALUES (sqlc.arg(org_id), sqlc.arg(name), '', sqlc.arg(timezone), sqlc.arg(currency), 'group', sqlc.arg(features)::text[], false, false)
RETURNING id;

-- UpdateGroupSite changes a group; the automatic group keeps its name.
-- name: UpdateGroupSite :execrows
UPDATE sites SET name = CASE WHEN all_sites THEN name ELSE sqlc.arg(name) END, timezone = sqlc.arg(timezone),
    currency = sqlc.arg(currency), features = sqlc.arg(features)::text[]
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND kind = 'group';

-- name: ClearGroupMembers :exec
DELETE FROM group_sites WHERE org_id = $1 AND group_id = $2;

-- AddGroupMembers inserts the members that are websites and apps (not groups) of the org and returns how many it added.
-- name: AddGroupMembers :execrows
INSERT INTO group_sites (org_id, group_id, site_id)
SELECT sqlc.arg(org_id), sqlc.arg(group_id), s.id FROM sites s
WHERE s.org_id = sqlc.arg(org_id) AND s.id = ANY(sqlc.arg(site_ids)::int[]) AND s.kind <> 'group';
