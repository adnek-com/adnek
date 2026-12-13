-- +goose Up
-- Mobile and desktop apps: the site profile "app" and its module "app" (App reports).
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_profile_check;
ALTER TABLE sites ADD CONSTRAINT sites_profile_check CHECK (profile IN ('website', 'shop', 'saas', 'landing', 'app'));
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app}'::text[]);
ALTER TABLE orgs DROP CONSTRAINT IF EXISTS orgs_default_site_profile_check;
ALTER TABLE orgs ADD CONSTRAINT orgs_default_site_profile_check
    CHECK (default_site_profile IN ('website', 'shop', 'saas', 'landing', 'app'));

-- +goose Down
UPDATE sites SET profile = 'website' WHERE profile = 'app';
UPDATE sites SET modules = array_remove(modules, 'app');
UPDATE orgs SET default_site_profile = 'website' WHERE default_site_profile = 'app';
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_profile_check;
ALTER TABLE sites ADD CONSTRAINT sites_profile_check CHECK (profile IN ('website', 'shop', 'saas', 'landing'));
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights}'::text[]);
ALTER TABLE orgs DROP CONSTRAINT IF EXISTS orgs_default_site_profile_check;
ALTER TABLE orgs ADD CONSTRAINT orgs_default_site_profile_check
    CHECK (default_site_profile IN ('website', 'shop', 'saas', 'landing'));
