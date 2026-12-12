-- +goose Up
-- Per-site first-party tracking host (docs/tracking/multi-domain.md), e.g. analytics.example.com for www.example.com. The API checks
-- that it shares the site's registrable domain. A host may serve several sites, but only of one org: the exclusion
-- constraint rejects the same host on sites of different orgs (btree_gist is a trusted extension, PG 13+).
CREATE EXTENSION IF NOT EXISTS btree_gist;
ALTER TABLE sites
    ADD COLUMN tracking_host text CHECK (tracking_host <> '' AND tracking_host = lower(tracking_host)),
    ADD COLUMN tracking_host_strict boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT sites_tracking_host_strict_check CHECK (NOT tracking_host_strict OR tracking_host IS NOT NULL),
    ADD CONSTRAINT sites_tracking_host_org_excl EXCLUDE USING gist (tracking_host WITH =, org_id WITH <>);

-- +goose Down
ALTER TABLE sites DROP COLUMN tracking_host_strict, DROP COLUMN tracking_host;
