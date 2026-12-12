-- +goose Up
-- Feature modules per site: the optional report areas that are on, and the profile that
-- seeded them. Existing sites keep what they showed: every module, ecommerce only where it was switched on.
-- ecommerce_enabled moves into modules (the API keeps the field as a mirror of the ecommerce module).
ALTER TABLE sites
    ADD COLUMN profile text NOT NULL DEFAULT 'website' CHECK (profile IN ('website', 'shop', 'saas', 'landing')),
    ADD COLUMN modules text[] NOT NULL DEFAULT '{behavior,search,insights}'
        CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights}'::text[]);
UPDATE sites SET
    modules = CASE WHEN ecommerce_enabled
        THEN '{ecommerce,funnels,behavior,performance,search,content,insights}'::text[]
        ELSE '{funnels,behavior,performance,search,content,insights}'::text[] END,
    profile = CASE WHEN ecommerce_enabled THEN 'shop' ELSE 'website' END;
ALTER TABLE sites DROP COLUMN ecommerce_enabled;

-- +goose Down
ALTER TABLE sites ADD COLUMN ecommerce_enabled boolean NOT NULL DEFAULT false;
UPDATE sites SET ecommerce_enabled = 'ecommerce' = ANY(modules);
ALTER TABLE sites DROP COLUMN modules, DROP COLUMN profile;
