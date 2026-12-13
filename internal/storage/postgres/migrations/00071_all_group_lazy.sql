-- +goose Up
-- The automatic group "All websites and apps" (00070) exists only once an org has two websites or apps: it is only
-- listed from two on, and created eagerly it took the first site id of a fresh install (site 1 was a group, not the
-- website bootstrap created).
--
-- 1. No group when an org is created; the org's second website or app creates it (trigger on sites, below), with the
--    zone and currency of the org's first website or app.
-- 2. Automatic groups of orgs with fewer than two websites or apps are deleted, unless something saved refers to them
--    (they are not listed then, and deleting would cascade to the saved rows); those stay as they are.
DROP TRIGGER orgs_create_all_group ON orgs;
DROP FUNCTION orgs_create_all_group();

-- Race-safe: concurrent inserts into one org serialise on the advisory lock, and the count after it (a new snapshot
-- per statement under READ COMMITTED) sees the other's committed row; sites_org_all_key stops a second group.
-- ponytail: a REPEATABLE READ transaction keeps its snapshot, so two such concurrent first inserts can leave an org
-- with two websites and no group until its next website or app; no code path creates sites that way.
-- +goose StatementBegin
CREATE FUNCTION sites_create_all_group() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'group' OR EXISTS (SELECT 1 FROM sites WHERE org_id = NEW.org_id AND all_sites) THEN
        RETURN NULL;
    END IF;
    PERFORM pg_advisory_xact_lock(hashtext('adnek_all_group'), NEW.org_id);
    INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site, all_sites)
    SELECT NEW.org_id, 'All websites and apps', '', f.timezone, f.currency, 'group',
        '{funnels,behavior,internal_search,insights}', false, false, true
    FROM (SELECT timezone, currency FROM sites WHERE org_id = NEW.org_id AND kind <> 'group' ORDER BY id LIMIT 1) f
    WHERE (SELECT count(*) FROM sites WHERE org_id = NEW.org_id AND kind <> 'group') >= 2
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sites_create_all_group AFTER INSERT ON sites FOR EACH ROW EXECUTE FUNCTION sites_create_all_group();

DELETE FROM sites s
WHERE s.all_sites
    AND (SELECT count(*) FROM sites m WHERE m.org_id = s.org_id AND m.kind <> 'group') < 2
    AND NOT EXISTS (SELECT 1 FROM goals r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM site_grants r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM segments r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM alerts r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM funnels r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM dashboards r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM dashboard_shares r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM custom_dimensions r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM custom_reports r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM annotations r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM event_webhooks r WHERE r.site_id = s.id)
    AND NOT EXISTS (SELECT 1 FROM scheduled_reports r WHERE s.id = ANY(r.site_ids));

-- +goose Down
DROP TRIGGER sites_create_all_group ON sites;
DROP FUNCTION sites_create_all_group();
INSERT INTO sites (org_id, name, domain, timezone, currency, kind, features, visitor_log_enabled, cross_site, all_sites)
SELECT o.id, 'All websites and apps', '', coalesce(f.timezone, 'UTC'), coalesce(f.currency, 'EUR'), 'group',
    '{funnels,behavior,internal_search,insights}', false, false, true
FROM orgs o LEFT JOIN LATERAL (
    SELECT s.timezone, s.currency FROM sites s WHERE s.org_id = o.id AND s.kind <> 'group' ORDER BY s.id LIMIT 1
) f ON true
WHERE NOT EXISTS (SELECT 1 FROM sites a WHERE a.org_id = o.id AND a.all_sites);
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
