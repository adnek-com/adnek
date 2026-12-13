-- +goose Up
-- 0.1.0 terminology (docs/development: kind, features, groups, channels).
--
-- sites.kind (website, app, group) replaces profile and rollup: a roll-up becomes a group, the app profile an app,
-- every other profile a website (shop, saas and landing only seeded features, the new preset does that unsaved).
-- sites.features replaces modules, with the feature search renamed internal_search. site_rollups becomes group_sites.
--
-- Rolling update: old pods keep reading and writing profile, rollup, modules and site_rollups until they are gone.
-- The trigger keeps both column sets in step (an INSERT that leaves kind or features NULL comes from an old pod),
-- and the view site_rollups (security_invoker, so row-level security of group_sites applies) is auto-updatable.
-- ponytail: one release of double bookkeeping; the next release drops the trigger, the view and the columns
-- profile, rollup, modules and orgs.default_site_profile (no longer read by the app).
ALTER TABLE sites
    ADD COLUMN kind text CHECK (kind IN ('website', 'app', 'group')),
    ADD COLUMN features text[]
        CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app}'::text[]);

-- +goose StatementBegin
CREATE FUNCTION sites_sync_kind_features() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.kind IS NULL
        OR TG_OP = 'UPDATE' AND NEW.kind IS NOT DISTINCT FROM OLD.kind
            AND (NEW.rollup IS DISTINCT FROM OLD.rollup OR NEW.profile IS DISTINCT FROM OLD.profile) THEN
        NEW.kind := CASE WHEN NEW.rollup THEN 'group' WHEN NEW.profile = 'app' THEN 'app' ELSE 'website' END;
    ELSE
        NEW.rollup := NEW.kind = 'group';
        NEW.profile := CASE WHEN NEW.kind = 'app' THEN 'app' WHEN NEW.profile = 'app' THEN 'website' ELSE NEW.profile END;
    END IF;
    IF TG_OP = 'INSERT' AND NEW.features IS NULL
        OR TG_OP = 'UPDATE' AND NEW.features IS NOT DISTINCT FROM OLD.features AND NEW.modules IS DISTINCT FROM OLD.modules THEN
        NEW.features := array_replace(NEW.modules, 'search', 'internal_search');
    ELSE
        NEW.modules := array_replace(NEW.features, 'internal_search', 'search');
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

UPDATE sites SET
    kind = CASE WHEN rollup THEN 'group' WHEN profile = 'app' THEN 'app' ELSE 'website' END,
    features = array_replace(modules, 'search', 'internal_search');
ALTER TABLE sites ALTER COLUMN kind SET NOT NULL, ALTER COLUMN features SET NOT NULL;
CREATE TRIGGER sites_sync_kind_features BEFORE INSERT OR UPDATE ON sites
    FOR EACH ROW EXECUTE FUNCTION sites_sync_kind_features();
-- A group has no domain; real sites keep theirs (was: domain <> '' OR rollup, which the trigger keeps in step).
ALTER TABLE sites DROP CONSTRAINT sites_domain_check;
ALTER TABLE sites ADD CONSTRAINT sites_domain_check CHECK (domain <> '' OR kind = 'group');

ALTER TABLE site_rollups RENAME TO group_sites;
ALTER TABLE group_sites RENAME COLUMN rollup_id TO group_id;
ALTER TABLE group_sites RENAME CONSTRAINT site_rollups_pkey TO group_sites_pkey;
ALTER INDEX site_rollups_site_idx RENAME TO group_sites_site_idx;
CREATE VIEW site_rollups WITH (security_invoker = true) AS SELECT org_id, group_id AS rollup_id, site_id FROM group_sites;

-- +goose Down
DROP VIEW site_rollups;
ALTER INDEX group_sites_site_idx RENAME TO site_rollups_site_idx;
ALTER TABLE group_sites RENAME CONSTRAINT group_sites_pkey TO site_rollups_pkey;
ALTER TABLE group_sites RENAME COLUMN group_id TO rollup_id;
ALTER TABLE group_sites RENAME TO site_rollups;
ALTER TABLE sites DROP CONSTRAINT sites_domain_check;
ALTER TABLE sites ADD CONSTRAINT sites_domain_check CHECK (domain <> '' OR rollup);
DROP TRIGGER sites_sync_kind_features ON sites;
DROP FUNCTION sites_sync_kind_features();
ALTER TABLE sites DROP COLUMN features, DROP COLUMN kind;
