-- +goose Up
-- One site per domain within an org (createSite/updateSite answer 409). lower(): sites created before the API
-- normalised domains may be mixed case.
CREATE UNIQUE INDEX sites_org_domain_key ON sites (org_id, lower(domain));

-- +goose Down
DROP INDEX sites_org_domain_key;
