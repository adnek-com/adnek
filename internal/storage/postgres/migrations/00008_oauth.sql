-- +goose Up
-- OAuth 2.1 authorization server: clients (CIMD cache, DCR), grants, single-use codes and
-- opaque access/refresh tokens. Secrets are stored as SHA-256 only. Global tables (no RLS, §4.6) except the
-- grant's org binding.
CREATE TABLE oauth_clients (
    client_id           text PRIMARY KEY CHECK (client_id <> ''),   -- CIMD URL, or random id for DCR / pre-registered
    registration        text NOT NULL CHECK (registration IN ('cimd', 'dcr', 'preregistered')),   -- preregistered: P2
    org_id              integer REFERENCES orgs ON DELETE CASCADE,  -- only for org-scoped pre-registered clients
    name                text NOT NULL,
    client_uri          text,
    logo_uri            text,
    redirect_uris       text[] NOT NULL CHECK (cardinality(redirect_uris) > 0),   -- https:// or http:// on a loopback host
    auth_method         text NOT NULL DEFAULT 'none' CHECK (auth_method IN ('none', 'client_secret_basic', 'private_key_jwt')),
    secret_hash         bytea,
    metadata            jsonb NOT NULL DEFAULT '{}',   -- CIMD document / DCR request as received
    metadata_expires_at timestamptz,                   -- CIMD cache (5 min – 24 h)
    created_at          timestamptz NOT NULL DEFAULT now(),
    last_used_at        timestamptz,
    disabled_at         timestamptz
);

-- A grant lives only as long as the membership it was consented under: removing the member deletes it (§2.2).
CREATE TABLE oauth_grants (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id       integer NOT NULL,
    user_id      bigint  NOT NULL,
    client_id    text    NOT NULL REFERENCES oauth_clients ON DELETE CASCADE,
    resource     text    NOT NULL,                 -- canonical URI: {base}/mcp or {base}/api/v1
    scopes       text[]  NOT NULL,                 -- as granted (coverage via authz.Covers)
    site_ids     integer[],                        -- NULL = all sites the user can access
    refresh_days integer NOT NULL CHECK (refresh_days BETWEEN 1 AND 90),   -- sliding refresh lifetime (consent choice)
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    expires_at   timestamptz NOT NULL,             -- absolute end of the refresh chain
    revoked_at   timestamptz,
    FOREIGN KEY (org_id, user_id) REFERENCES memberships (org_id, user_id) ON DELETE CASCADE
);
CREATE INDEX oauth_grants_org_user_idx ON oauth_grants (org_id, user_id) WHERE revoked_at IS NULL;
CREATE INDEX oauth_grants_client_idx ON oauth_grants (client_id);

CREATE TABLE oauth_codes (               -- single use, 60 s
    code_hash      bytea PRIMARY KEY,
    client_id      text NOT NULL REFERENCES oauth_clients ON DELETE CASCADE,
    user_id        bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    org_id         integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    redirect_uri   text NOT NULL,
    code_challenge text NOT NULL,                  -- S256 only
    resource       text NOT NULL,
    scopes         text[] NOT NULL,
    site_ids       integer[],
    refresh_days   integer NOT NULL,
    expires_at     timestamptz NOT NULL,
    used_at        timestamptz,
    grant_id       bigint REFERENCES oauth_grants ON DELETE CASCADE   -- set on first redemption; replay revokes it
);

CREATE TABLE oauth_tokens (
    token_hash bytea PRIMARY KEY,                  -- SHA-256 of the adko_/adkr_ token
    grant_id   bigint NOT NULL REFERENCES oauth_grants ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('access', 'refresh')),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at    timestamptz                         -- refresh: set on rotation; reuse ⇒ revoke the grant
);
CREATE INDEX oauth_tokens_grant_idx ON oauth_tokens (grant_id);

-- +goose Down
DROP TABLE oauth_tokens;
DROP TABLE oauth_codes;
DROP TABLE oauth_grants;
DROP TABLE oauth_clients;
