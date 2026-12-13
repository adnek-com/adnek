-- +goose Up
-- 0.1.0 terminology, groups wave (docs/development: groups and cross-site visitors).
--
-- 1. Site groups become one organization setting, cross-site visitors (orgs.cross_site_*), with an include switch
--    per website and app (sites.cross_site, default true). An org with exactly one site group takes over its
--    mechanisms and controller confirmation; its members stay included, every other website and app of the org is
--    excluded. An org with several site groups gets everything off and the audit entry
--    cross_site.migration_needs_review (sharing is never widened silently). Orgs without site groups: off.
-- 2. Every site group with saved funnels becomes a group (kind group, same name, members, the first member's zone
--    and currency), and its funnels become ordinary funnels of that group: mode across_visits (people), the window in
--    seconds, steps {site_id, path_starts_with path | goal_id goal | path_starts_with "/" for any page, label}.
--    Funnel windows may now be up to 30 days (group funnels allowed 30).
-- 3. Every org gets its automatic group "All websites and apps" (sites.all_sites, members resolved at query time),
--    now and for every org created later (trigger).
--
-- Rolling update: site_groups, site_group_members and group_funnels stay one release, read-only (old pods keep
-- reading them; their writes fail instead of being lost silently). The GDPR user-id search keeps trying the hashes of
-- every site group id ever issued (MaxSiteGroupID reads the identity sequence of site_groups).
-- ponytail: the next release drops the three tables and the read-only trigger; it must keep the last issued site
-- group id first (e.g. a constant in a small table) so the GDPR search still finds ids hashed under old group keys.
ALTER TABLE orgs
    ADD COLUMN cross_site_cookieless   boolean NOT NULL DEFAULT false,
    ADD COLUMN cross_site_consented    boolean NOT NULL DEFAULT false,
    ADD COLUMN cross_site_user_ids     boolean NOT NULL DEFAULT false,
    ADD COLUMN cross_site_confirmed_at timestamptz,
    ADD COLUMN cross_site_confirmed_by bigint REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE sites
    ADD COLUMN cross_site boolean NOT NULL DEFAULT true,
    ADD COLUMN all_sites  boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT sites_all_sites_check CHECK (NOT all_sites OR kind = 'group');
CREATE UNIQUE INDEX sites_org_all_key ON sites (org_id) WHERE all_sites;

ALTER TABLE funnels DROP CONSTRAINT funnels_window_seconds_check;
ALTER TABLE funnels ADD CONSTRAINT funnels_window_seconds_check CHECK (window_seconds BETWEEN 0 AND 2592000);

-- 1. Cross-site visitors.
UPDATE orgs o SET cross_site_cookieless = g.share_cookieless, cross_site_consented = g.share_consented,
    cross_site_user_ids = g.share_user_ids, cross_site_confirmed_at = g.controller_confirmed_at,
    cross_site_confirmed_by = g.controller_confirmed_by
FROM (SELECT org_id, min(id) AS group_id FROM site_groups GROUP BY org_id HAVING count(*) = 1) sg
JOIN site_groups g ON g.id = sg.group_id
WHERE o.id = sg.org_id;
UPDATE sites s SET cross_site = EXISTS (SELECT 1 FROM site_group_members m WHERE m.site_id = s.id)
FROM (SELECT org_id FROM site_groups GROUP BY org_id HAVING count(*) = 1) sg
WHERE s.org_id = sg.org_id AND s.kind <> 'group';

SELECT audit_ensure_partitions(2);
INSERT INTO audit_events (org_id, actor_type, actor_label, action, target_type, target_id, outcome, details)
SELECT g.org_id, 'system', 'migration', CASE WHEN count(*) OVER (PARTITION BY g.org_id) = 1
        THEN 'cross_site.migrated' ELSE 'cross_site.migration_needs_review' END,
    'site_group', g.id::text, 'success',
    jsonb_build_object('name', g.name, 'cookieless', g.share_cookieless, 'consented', g.share_consented,
        'user_ids', g.share_user_ids, 'controller_confirmed_at', g.controller_confirmed_at,
        'site_ids', (SELECT coalesce(jsonb_agg(m.site_id ORDER BY m.site_id), '[]') FROM site_group_members m WHERE m.group_id = g.id))
FROM site_groups g;

-- 2. Group funnels.
-- +goose StatementBegin
DO $$
DECLARE
    g   record;
    tz  text;
    cur text;
    gid integer;
BEGIN
    FOR g IN SELECT * FROM site_groups sg WHERE EXISTS (SELECT 1 FROM group_funnels f WHERE f.group_id = sg.id) ORDER BY sg.id LOOP
        tz := NULL;
        cur := NULL;
        SELECT s.timezone, s.currency INTO tz, cur FROM site_group_members m JOIN sites s ON s.id = m.site_id
        WHERE m.group_id = g.id ORDER BY s.id LIMIT 1;
        -- Features: the union of the members' (app reports aside), plus funnels.
        INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site)
        VALUES (g.org_id, g.name, '', coalesce(tz, 'UTC'), coalesce(cur, 'EUR'), 'group',
            (SELECT array_agg(DISTINCT f ORDER BY f) FROM (
                SELECT unnest(s.features) AS f FROM site_group_members m JOIN sites s ON s.id = m.site_id WHERE m.group_id = g.id
                UNION SELECT 'funnels') u WHERE f <> 'app'),
            false, false)
        RETURNING id INTO gid;
        INSERT INTO group_sites (org_id, group_id, site_id)
        SELECT g.org_id, gid, m.site_id FROM site_group_members m WHERE m.group_id = g.id;
        INSERT INTO funnels (org_id, site_id, name, steps, window_seconds, mode, created_at, updated_at)
        SELECT f.org_id, gid, f.name,
            (SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
                'type', CASE WHEN coalesce((e.st->>'goal_id')::bigint, 0) <> 0 THEN 'goal_id' ELSE 'path_starts_with' END,
                'value', CASE
                    WHEN coalesce((e.st->>'goal_id')::bigint, 0) <> 0 THEN e.st->>'goal_id'
                    WHEN coalesce(e.st->>'path', '') = '' THEN '/'
                    WHEN left(e.st->>'path', 1) = '/' THEN left(e.st->>'path', 512)
                    ELSE left('/' || (e.st->>'path'), 512) END,
                'label', nullif(e.st->>'label', ''),
                'site_id', (e.st->>'site_id')::integer)) ORDER BY e.ord)
             FROM jsonb_array_elements(f.steps) WITH ORDINALITY AS e(st, ord)),
            f.window_days * 86400, 'across_visits', f.created_at, f.updated_at
        FROM group_funnels f WHERE f.group_id = g.id;
    END LOOP;
END $$;
-- +goose StatementEnd

-- Read-only for the rest of this release (old pods).
-- +goose StatementBegin
CREATE FUNCTION site_groups_read_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'site groups were replaced by the organization setting cross-site visitors and groups (adnek 0.1.0)'
        USING ERRCODE = 'read_only_sql_transaction';
END $$;
-- +goose StatementEnd
CREATE TRIGGER site_groups_read_only BEFORE INSERT OR UPDATE ON site_groups
    FOR EACH ROW EXECUTE FUNCTION site_groups_read_only();
CREATE TRIGGER site_groups_read_only BEFORE INSERT OR UPDATE ON site_group_members
    FOR EACH ROW EXECUTE FUNCTION site_groups_read_only();
CREATE TRIGGER site_groups_read_only BEFORE INSERT OR UPDATE ON group_funnels
    FOR EACH ROW EXECUTE FUNCTION site_groups_read_only();

-- 3. All websites and apps.
INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site, all_sites)
SELECT o.id, 'All websites and apps', '', coalesce(f.timezone, 'UTC'), coalesce(f.currency, 'EUR'), 'group',
    '{funnels,behavior,internal_search,insights}', false, false, true
FROM orgs o LEFT JOIN LATERAL (
    SELECT s.timezone, s.currency FROM sites s WHERE s.org_id = o.id AND s.kind <> 'group' ORDER BY s.id LIMIT 1
) f ON true;

-- A new org's automatic group, whatever the caller's scope (as orgs_create_policy, migration 00044).
-- +goose StatementBegin
CREATE FUNCTION orgs_create_all_group() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site, all_sites)
    VALUES (NEW.id, 'All websites and apps', '', 'UTC', 'EUR', 'group', '{funnels,behavior,internal_search,insights}',
        false, false, true);
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER orgs_create_all_group AFTER INSERT ON orgs FOR EACH ROW EXECUTE FUNCTION orgs_create_all_group();

-- +goose Down
DROP TRIGGER orgs_create_all_group ON orgs;
DROP FUNCTION orgs_create_all_group();
DELETE FROM sites WHERE all_sites;
DROP TRIGGER site_groups_read_only ON group_funnels;
DROP TRIGGER site_groups_read_only ON site_group_members;
DROP TRIGGER site_groups_read_only ON site_groups;
DROP FUNCTION site_groups_read_only();
-- Groups and funnels made from site groups stay (ordinary groups and funnels).
UPDATE funnels SET window_seconds = 604800 WHERE window_seconds > 604800;
ALTER TABLE funnels DROP CONSTRAINT funnels_window_seconds_check;
ALTER TABLE funnels ADD CONSTRAINT funnels_window_seconds_check CHECK (window_seconds BETWEEN 0 AND 604800);
DROP INDEX sites_org_all_key;
ALTER TABLE sites DROP CONSTRAINT sites_all_sites_check, DROP COLUMN all_sites, DROP COLUMN cross_site;
ALTER TABLE orgs DROP COLUMN cross_site_confirmed_by, DROP COLUMN cross_site_confirmed_at, DROP COLUMN cross_site_user_ids,
    DROP COLUMN cross_site_consented, DROP COLUMN cross_site_cookieless;
