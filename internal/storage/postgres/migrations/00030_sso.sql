-- +goose Up
-- Single sign-on per organization: one OIDC connection per org, DNS-verified domains, linked IdP
-- identities, the "SSO required" policy and the connection a session signed in with.
-- Deviations from the §4.9 sketch: explicit columns instead of a config jsonb (sqlc types them), one connection
-- per org, org_domains keyed by (org_id, domain) so an unverified claim cannot squat a domain (only a verified
-- domain is unique), no instance-wide env connection yet. SAML is not built; type keeps the slot.

CREATE TABLE sso_connections (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id          integer NOT NULL UNIQUE REFERENCES orgs ON DELETE CASCADE,
    type            text NOT NULL DEFAULT 'oidc' CHECK (type IN ('oidc', 'saml')),
    issuer          text NOT NULL CHECK (issuer <> ''),
    client_id       text NOT NULL CHECK (client_id <> ''),
    secret_enc      bytea,                                   -- client secret, AES-256-GCM envelope (ADNEK_SECRET_KEY)
    allowed_domains text[] NOT NULL DEFAULT '{}',            -- empty = every verified domain of the org
    jit_enabled     boolean NOT NULL DEFAULT true,
    default_role    text NOT NULL DEFAULT 'viewer' CHECK (default_role IN ('admin', 'analyst', 'viewer', 'member', 'billing')),
    groups_claim    text NOT NULL DEFAULT 'groups',
    role_mapping    jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(role_mapping) = 'array'),   -- [{group, role}], never owner
    enabled         boolean NOT NULL DEFAULT false,
    created_by      bigint REFERENCES users ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE org_domains (
    org_id             integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    domain             text NOT NULL CHECK (domain <> '' AND domain = lower(domain)),
    verification_token text NOT NULL,                        -- DNS TXT _adnek-challenge.<domain> = adnek-verification=<token>
    verified_at        timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, domain)
);
CREATE UNIQUE INDEX org_domains_verified_key ON org_domains (domain) WHERE verified_at IS NOT NULL;

CREATE TABLE user_identities (
    connection_id bigint NOT NULL REFERENCES sso_connections ON DELETE CASCADE,
    subject       text   NOT NULL,                           -- OIDC sub
    user_id       bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,                               -- drives sso_token_reauth_days
    PRIMARY KEY (connection_id, subject)
);
CREATE INDEX user_identities_user_idx ON user_identities (user_id);

ALTER TABLE org_policies
    ADD COLUMN sso_enforced          boolean NOT NULL DEFAULT false,
    ADD COLUMN sso_token_reauth_days integer NOT NULL DEFAULT 7 CHECK (sso_token_reauth_days BETWEEN 1 AND 90);

ALTER TABLE sessions ADD COLUMN sso_connection_id bigint REFERENCES sso_connections ON DELETE SET NULL;

-- +goose Down
ALTER TABLE sessions DROP COLUMN sso_connection_id;
ALTER TABLE org_policies DROP COLUMN sso_enforced, DROP COLUMN sso_token_reauth_days;
DROP TABLE user_identities;
DROP TABLE org_domains;
DROP TABLE sso_connections;
