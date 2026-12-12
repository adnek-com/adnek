-- +goose Up
-- Saved Explorer reports: a named semantic-query definition per site, computed at query
-- time like every report. Visibility as segments and dashboards: private = only the creator, org = everyone who can
-- read the site.
CREATE TABLE custom_reports (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id                       integer NOT NULL,
    name                          text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    description                   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    definition                    jsonb NOT NULL CHECK (jsonb_typeof(definition) = 'object'),
    visibility                    text NOT NULL CHECK (visibility IN ('private', 'org')),
    -- ponytail: SET NULL keeps shared reports when their creator is deleted; a private one becomes an invisible
    -- orphan (as segments). Add a cleanup job if orphans ever matter.
    created_by_user_id            bigint REFERENCES users ON DELETE SET NULL,
    created_by_service_account_id bigint REFERENCES service_accounts ON DELETE SET NULL,
    created_at                    timestamptz NOT NULL DEFAULT now(),
    updated_at                    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX custom_reports_org_site_idx ON custom_reports (org_id, site_id);

-- Annotations: a dated note on a site's charts, e.g. a deploy or a campaign start.
-- end_day NULL = a single day. private = only the creator, org = everyone who can read the site.
CREATE TABLE annotations (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id                       integer NOT NULL,
    day                           date NOT NULL,
    end_day                       date CHECK (end_day IS NULL OR end_day >= day),
    note                          text NOT NULL CHECK (note <> '' AND char_length(note) <= 500),
    visibility                    text NOT NULL CHECK (visibility IN ('private', 'org')),
    created_by_user_id            bigint REFERENCES users ON DELETE SET NULL,
    created_by_service_account_id bigint REFERENCES service_accounts ON DELETE SET NULL,
    created_at                    timestamptz NOT NULL DEFAULT now(),
    updated_at                    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX annotations_org_site_day_idx ON annotations (org_id, site_id, day);

-- +goose Down
DROP TABLE annotations;
DROP TABLE custom_reports;
