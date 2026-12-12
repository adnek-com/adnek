-- +goose Up
-- Compliance switches per site (docs/privacy-and-compliance.md). Presets are not stored: the API reports the preset whose
-- settings equal the site's, else "custom".
-- consent_mode: optional (cookieless counting, consent adds a persistent visitor id), cookieless (consent ignored,
-- never a persistent id), required (events without consent are dropped by the collector).
-- location_detail: the finest stored geo level (region and city are dropped below it).
ALTER TABLE sites
    ADD COLUMN consent_mode text NOT NULL DEFAULT 'optional' CHECK (consent_mode IN ('optional', 'cookieless', 'required')),
    ADD COLUMN location_detail text NOT NULL DEFAULT 'city' CHECK (location_detail IN ('city', 'region', 'country'));

-- +goose Down
ALTER TABLE sites
    DROP COLUMN consent_mode,
    DROP COLUMN location_detail;
