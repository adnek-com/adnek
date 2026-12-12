-- +goose Up
-- Custom dashboards: a named grid of typed widget specs (semantic
-- queries) stored as one jsonb array. site_id NULL = every site of the org (renders against the viewed site).
-- Visibility as segments: private = only the creator, org = everyone who can read the site.
CREATE TABLE dashboards (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id                       integer,
    name                          text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    layout                        jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(layout) = 'array'),
    visibility                    text NOT NULL CHECK (visibility IN ('private', 'org')),
    -- ponytail: SET NULL keeps shared dashboards when their creator is deleted; a private one becomes an
    -- invisible orphan (as segments). Add a cleanup job if orphans ever matter.
    created_by_user_id            bigint REFERENCES users ON DELETE SET NULL,
    created_by_service_account_id bigint REFERENCES service_accounts ON DELETE SET NULL,
    created_at                    timestamptz NOT NULL DEFAULT now(),
    updated_at                    timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX dashboards_org_site_idx ON dashboards (org_id, site_id);

-- Public read-only links (shares:manage). The token is the secret; only its SHA-256 (hex) is stored. The site,
-- period, comparison and filter are frozen on the link; embed_origins is the frame-ancestors allowlist
-- (empty = not embeddable). Revoked links keep their row for the audit trail.
CREATE TABLE dashboard_shares (
    id                            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                        integer NOT NULL,
    dashboard_id                  bigint NOT NULL REFERENCES dashboards ON DELETE CASCADE,
    site_id                       integer NOT NULL,
    token_hash                    text NOT NULL UNIQUE,
    token_hint                    text NOT NULL,
    period                        text NOT NULL,
    period_from                   date,
    period_to                     date,
    compare                       text NOT NULL CHECK (compare IN ('previous', 'year', 'off')),
    filter                        text NOT NULL DEFAULT '' CHECK (char_length(filter) <= 4000),
    embed_origins                 text[] NOT NULL DEFAULT '{}' CHECK (cardinality(embed_origins) <= 10),
    created_by_user_id            bigint REFERENCES users ON DELETE SET NULL,
    created_by_service_account_id bigint REFERENCES service_accounts ON DELETE SET NULL,
    created_at                    timestamptz NOT NULL DEFAULT now(),
    expires_at                    timestamptz,
    revoked_at                    timestamptz,
    last_used_at                  timestamptz,
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX dashboard_shares_dashboard_idx ON dashboard_shares (org_id, dashboard_id);

-- +goose Down
DROP TABLE dashboard_shares;
DROP TABLE dashboards;
