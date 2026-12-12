-- +goose Up
-- Roll-ups: a virtual site that reports on several real sites of the same org. It is a
-- sites row (rollup = true, no domain, never tracked) so every site-scoped report, saved report and annotation works
-- on it; the API expands it to its members (site_id IN (...)) after checking stats:read on each of them.
ALTER TABLE sites ADD COLUMN rollup boolean NOT NULL DEFAULT false;
ALTER TABLE sites DROP CONSTRAINT sites_domain_check;
ALTER TABLE sites ADD CONSTRAINT sites_domain_check CHECK (domain <> '' OR rollup);
DROP INDEX sites_org_domain_key;
CREATE UNIQUE INDEX sites_org_domain_key ON sites (org_id, lower(domain)) WHERE domain <> '';

-- Members of a roll-up: real sites of the roll-up's org (the API rejects roll-ups as members). Deleting a member
-- removes it from its roll-ups; deleting a roll-up removes its member rows.
CREATE TABLE site_rollups (
    org_id    integer NOT NULL,
    rollup_id integer NOT NULL,
    site_id   integer NOT NULL,
    PRIMARY KEY (rollup_id, site_id),
    CHECK (rollup_id <> site_id),
    FOREIGN KEY (org_id, rollup_id) REFERENCES sites (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX site_rollups_site_idx ON site_rollups (site_id);

-- +goose Down
DROP TABLE site_rollups;
DELETE FROM sites WHERE rollup;
DROP INDEX sites_org_domain_key;
CREATE UNIQUE INDEX sites_org_domain_key ON sites (org_id, lower(domain));
ALTER TABLE sites DROP CONSTRAINT sites_domain_check;
ALTER TABLE sites ADD CONSTRAINT sites_domain_check CHECK (domain <> '');
ALTER TABLE sites DROP COLUMN rollup;
