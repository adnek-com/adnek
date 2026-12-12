-- +goose Up
-- Saved segments: a name for a filter string in the Matomo segment syntax of the
-- URL `f` param. Applied at query time, so they are retroactive. site_id NULL = every site of the org.
-- Private segments are visible to their creator only; 'org' segments to everyone who can read the site.
CREATE TABLE segments (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id                       integer,
    name                          text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    description                   text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    filter                        text NOT NULL CHECK (filter <> '' AND char_length(filter) <= 4000),
    visibility                    text NOT NULL CHECK (visibility IN ('private', 'org')),
    -- ponytail: SET NULL keeps shared segments when their creator is deleted; a private one becomes an invisible
    -- orphan (no owner can match). Add a cleanup job if orphans ever matter.
    created_by_user_id            bigint REFERENCES users ON DELETE SET NULL,
    created_by_service_account_id bigint REFERENCES service_accounts ON DELETE SET NULL,
    created_at                    timestamptz NOT NULL DEFAULT now(),
    updated_at                    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
-- Names are unique among an org's shared segments and among one creator's private segments.
CREATE UNIQUE INDEX segments_org_name_key ON segments (org_id, name) WHERE visibility = 'org';
CREATE UNIQUE INDEX segments_user_name_key ON segments (org_id, created_by_user_id, name)
    WHERE visibility = 'private' AND created_by_user_id IS NOT NULL;
CREATE UNIQUE INDEX segments_sa_name_key ON segments (org_id, created_by_service_account_id, name)
    WHERE visibility = 'private' AND created_by_service_account_id IS NOT NULL;
CREATE INDEX segments_org_site_idx ON segments (org_id, site_id);

-- +goose Down
DROP TABLE segments;
