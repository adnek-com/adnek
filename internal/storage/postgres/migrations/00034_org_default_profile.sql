-- +goose Up
-- The site type an organization's new sites start as: Add site preselects it, and
-- createSite uses it when the request names no profile.
ALTER TABLE orgs
    ADD COLUMN default_site_profile text NOT NULL DEFAULT 'website'
        CHECK (default_site_profile IN ('website', 'shop', 'saas', 'landing'));

-- +goose Down
ALTER TABLE orgs DROP COLUMN default_site_profile;
