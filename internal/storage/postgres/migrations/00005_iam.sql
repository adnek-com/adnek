-- +goose Up
-- IAM foundation: every table and column marked P1, except the OAuth tables,
-- which ship with the authorization server. Additive only: the running release keeps reading api_tokens.scopes.
-- Deviations from §4.9: webauthn_credentials gains backup_eligible and uv_initialized (go-webauthn rejects a
-- login whose BE flag differs from the stored one); sessions.sso_connection_id and the P2/P3 policy columns come
-- with their phases; org_policies rows are created by a trigger so every org always has one.

-- Users and authenticators (global, no org_id).
CREATE TABLE users (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email             text NOT NULL CHECK (email <> '' AND email = lower(email)),
    email_verified_at timestamptz,
    name              text NOT NULL DEFAULT '',
    password_hash     text,                 -- PHC argon2id string; NULL = passkey/SSO only
    totp_secret_enc   bytea,                -- AES-256-GCM envelope; NULL = no TOTP
    totp_last_step    bigint,               -- replay protection
    is_instance_admin boolean NOT NULL DEFAULT false,
    status            text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    locale            text NOT NULL DEFAULT 'en',
    created_at        timestamptz NOT NULL DEFAULT now(),
    last_login_at     timestamptz
);
CREATE UNIQUE INDEX users_email_key ON users (email);

CREATE TABLE webauthn_credentials (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id         bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    credential_id   bytea NOT NULL UNIQUE,
    public_key      bytea NOT NULL,
    sign_count      bigint NOT NULL DEFAULT 0,
    aaguid          uuid,
    transports      text[] NOT NULL DEFAULT '{}',
    backup_eligible boolean NOT NULL DEFAULT false,
    backup_state    boolean NOT NULL DEFAULT false,
    uv_initialized  boolean NOT NULL DEFAULT false,
    name            text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at    timestamptz
);
CREATE INDEX webauthn_credentials_user_idx ON webauthn_credentials (user_id);

CREATE TABLE recovery_codes (
    user_id   bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    code_hash bytea  NOT NULL,              -- SHA-256 (50-bit codes, rate limited)
    used_at   timestamptz,
    PRIMARY KEY (user_id, code_hash)
);

CREATE TABLE sessions (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash   bytea NOT NULL UNIQUE,     -- SHA-256 of the 32-byte cookie value
    user_id      bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    auth_method  text NOT NULL CHECK (auth_method IN ('password', 'passkey', 'sso')),
    aal          smallint NOT NULL CHECK (aal IN (1, 2)),
    auth_time    timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),   -- global idle timeout; bumped at most once per minute
    expires_at   timestamptz NOT NULL,      -- absolute timeout
    ip_prefix    inet,                      -- /24 or /48
    user_agent   text NOT NULL DEFAULT '',  -- browser + OS family only
    revoked_at   timestamptz
);
CREATE INDEX sessions_user_idx ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE session_org_activity (     -- per-org idle timeout (§5.5)
    session_id   bigint  NOT NULL REFERENCES sessions ON DELETE CASCADE,
    org_id       integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, org_id)
);

CREATE TABLE login_attempts (           -- half-authenticated state after the password step (§5.1)
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    failures   smallint NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL
);

-- Tenancy.
ALTER TABLE orgs  ADD COLUMN slug text UNIQUE;
ALTER TABLE sites ADD CONSTRAINT sites_org_id_id_key UNIQUE (org_id, id);
ALTER TABLE sites ADD COLUMN visitor_log_enabled boolean NOT NULL DEFAULT true;

CREATE TABLE org_policies (
    org_id                     integer PRIMARY KEY REFERENCES orgs ON DELETE CASCADE,
    mfa_required               boolean NOT NULL DEFAULT false,
    login_methods              text[]  NOT NULL DEFAULT '{passkey,password,sso}',
    session_idle_minutes       integer NOT NULL DEFAULT 1440 CHECK (session_idle_minutes BETWEEN 15 AND 43200),
    session_max_hours          integer NOT NULL DEFAULT 336  CHECK (session_max_hours BETWEEN 1 AND 720),
    token_max_days             integer NOT NULL DEFAULT 365  CHECK (token_max_days BETWEEN 1 AND 3650),
    allow_non_expiring_tokens  boolean NOT NULL DEFAULT false,
    mcp_enabled                boolean NOT NULL DEFAULT true,
    mcp_client_policy          text    NOT NULL DEFAULT 'any_https' CHECK (mcp_client_policy IN ('any_https', 'allowlist')),
    mcp_client_allowlist       text[]  NOT NULL DEFAULT '{}',
    audit_retention_days       integer NOT NULL DEFAULT 180 CHECK (audit_retention_days BETWEEN 30 AND 2555),
    audit_retention_pending    integer,
    audit_retention_pending_at timestamptz,
    updated_at                 timestamptz NOT NULL DEFAULT now(),
    updated_by                 bigint REFERENCES users ON DELETE SET NULL
);
INSERT INTO org_policies (org_id) SELECT id FROM orgs;

-- +goose StatementBegin
CREATE FUNCTION orgs_create_policy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO org_policies (org_id) VALUES (NEW.id);
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER orgs_create_policy AFTER INSERT ON orgs FOR EACH ROW EXECUTE FUNCTION orgs_create_policy();

CREATE TABLE memberships (
    org_id       integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    user_id      bigint  NOT NULL REFERENCES users ON DELETE CASCADE,
    role         text    NOT NULL CHECK (role IN ('owner', 'admin', 'analyst', 'viewer', 'member', 'billing')),
    visitor_data boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    created_by   bigint REFERENCES users ON DELETE SET NULL,
    PRIMARY KEY (org_id, user_id)
);
CREATE INDEX memberships_user_idx ON memberships (user_id);

-- Every org that has an owner keeps at least one (§2.2). Checked at commit, so a transfer can demote and
-- promote in either order; deleting the org (or the user who is the last owner) is covered: the org is gone,
-- or the delete is rejected.
-- +goose StatementBegin
CREATE FUNCTION memberships_keep_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM orgs WHERE id = OLD.org_id)
       AND NOT EXISTS (SELECT 1 FROM memberships WHERE org_id = OLD.org_id AND role = 'owner') THEN
        RAISE EXCEPTION 'org % must keep at least one owner', OLD.org_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'memberships_keep_owner';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE CONSTRAINT TRIGGER memberships_keep_owner AFTER UPDATE OR DELETE ON memberships
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (OLD.role = 'owner')
    EXECUTE FUNCTION memberships_keep_owner();

CREATE TABLE service_accounts (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id       integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    name         text NOT NULL CHECK (name <> ''),
    description  text NOT NULL DEFAULT '',
    kind         text NOT NULL DEFAULT 'integration' CHECK (kind IN ('integration', 'agent', 'ci', 'legacy')),
    role         text NOT NULL CHECK (role IN ('admin', 'analyst', 'viewer', 'member')),
    visitor_data boolean NOT NULL DEFAULT false,
    expires_at   timestamptz,
    disabled_at  timestamptz,
    created_by   bigint REFERENCES users ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name),
    UNIQUE (org_id, id)
);

CREATE TABLE site_grants (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id             integer NOT NULL,
    site_id            integer NOT NULL,
    user_id            bigint,
    service_account_id bigint,
    role               text NOT NULL CHECK (role IN ('site_admin', 'analyst', 'viewer')),
    visitor_data       boolean NOT NULL DEFAULT false,
    created_at         timestamptz NOT NULL DEFAULT now(),
    created_by         bigint REFERENCES users ON DELETE SET NULL,
    CHECK (num_nonnulls(user_id, service_account_id) = 1),
    FOREIGN KEY (org_id, site_id)            REFERENCES sites (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, user_id)            REFERENCES memberships (org_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, service_account_id) REFERENCES service_accounts (org_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX site_grants_user_key ON site_grants (site_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX site_grants_sa_key   ON site_grants (site_id, service_account_id) WHERE service_account_id IS NOT NULL;
CREATE INDEX site_grants_org_user_idx    ON site_grants (org_id, user_id);
CREATE INDEX site_grants_sa_idx          ON site_grants (service_account_id) WHERE service_account_id IS NOT NULL;

CREATE TABLE invitations (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id       integer NOT NULL REFERENCES orgs ON DELETE CASCADE,
    email        text NOT NULL CHECK (email <> '' AND email = lower(email)),
    role         text NOT NULL CHECK (role IN ('owner', 'admin', 'analyst', 'viewer', 'member', 'billing')),
    visitor_data boolean NOT NULL DEFAULT false,
    site_grants  jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(site_grants) = 'array'),   -- [{site_id, role, visitor_data}]
    delivery     text NOT NULL CHECK (delivery IN ('email', 'link')),   -- only 'email' verifies the address (§5.4)
    token_hash   bytea NOT NULL UNIQUE,
    invited_by   bigint REFERENCES users ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    accepted_at  timestamptz,
    accepted_by  bigint REFERENCES users ON DELETE SET NULL,
    revoked_at   timestamptz
);
CREATE UNIQUE INDEX invitations_open_key ON invitations (org_id, email) WHERE accepted_at IS NULL AND revoked_at IS NULL;

-- Static tokens. Legacy rows (kind 'service', no owner) get a legacy service account in step M2
-- (iam.MigrateLegacyTokens), which then adds the api_tokens_owner_chk constraint.
ALTER TABLE api_tokens
    ADD COLUMN kind               text NOT NULL DEFAULT 'service' CHECK (kind IN ('personal', 'service')),
    ADD COLUMN user_id            bigint REFERENCES users ON DELETE CASCADE,
    ADD COLUMN service_account_id bigint REFERENCES service_accounts ON DELETE CASCADE,
    ADD COLUMN scopes_v2          text[],
    ADD COLUMN site_ids           integer[],
    ADD COLUMN last4              text NOT NULL DEFAULT '',
    ADD COLUMN created_by         bigint REFERENCES users ON DELETE SET NULL,
    ADD COLUMN revoked_at         timestamptz;
CREATE INDEX api_tokens_user_idx ON api_tokens (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX api_tokens_sa_idx   ON api_tokens (service_account_id) WHERE service_account_id IS NOT NULL;

-- Audit (append-only for the app role from P2). Monthly partitions are created ahead by
-- audit_ensure_partitions(), which the server calls on start and daily (§4.8).
CREATE TABLE audit_events (
    id              bigint GENERATED ALWAYS AS IDENTITY,
    occurred_at     timestamptz NOT NULL DEFAULT now(),
    org_id          integer,
    actor_type      text NOT NULL CHECK (actor_type IN ('user', 'service_account', 'staff', 'cli', 'system', 'anonymous')),
    actor_id        bigint,
    actor_label     text NOT NULL DEFAULT '',
    credential_type text,
    credential_id   bigint,
    oauth_client_id text,
    action          text NOT NULL,
    target_type     text,
    target_id       text,
    site_id         integer,
    outcome         text NOT NULL CHECK (outcome IN ('success', 'denied', 'failure')),
    ip              inet,
    user_agent      text,
    request_id      text,
    details         jsonb NOT NULL DEFAULT '{}',
    PRIMARY KEY (occurred_at, id)
) PARTITION BY RANGE (occurred_at);
CREATE INDEX audit_events_org_time_idx   ON audit_events (org_id, occurred_at DESC);
CREATE INDEX audit_events_org_actor_idx  ON audit_events (org_id, actor_type, actor_id, occurred_at DESC);
CREATE INDEX audit_events_org_action_idx ON audit_events (org_id, action, occurred_at DESC);

-- Creates the partitions for the current UTC month and the next months_ahead months. Idempotent; an
-- advisory lock serialises concurrent pods.
-- +goose StatementBegin
CREATE FUNCTION audit_ensure_partitions(months_ahead integer DEFAULT 2) RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    first_month timestamp := date_trunc('month', now() AT TIME ZONE 'UTC');
    m timestamp;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtext('adnek_audit_partitions'));
    FOR i IN 0..months_ahead LOOP
        m := first_month + make_interval(months => i);
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_events FOR VALUES FROM (%L) TO (%L)',
            'audit_events_' || to_char(m, 'YYYYMM'),
            m AT TIME ZONE 'UTC', (m + interval '1 month') AT TIME ZONE 'UTC');
    END LOOP;
END $$;
-- +goose StatementEnd
SELECT audit_ensure_partitions(2);

-- +goose Down
DROP TABLE audit_events;
DROP FUNCTION audit_ensure_partitions(integer);
ALTER TABLE api_tokens DROP CONSTRAINT IF EXISTS api_tokens_owner_chk;
ALTER TABLE api_tokens
    DROP COLUMN kind,
    DROP COLUMN user_id,
    DROP COLUMN service_account_id,
    DROP COLUMN scopes_v2,
    DROP COLUMN site_ids,
    DROP COLUMN last4,
    DROP COLUMN created_by,
    DROP COLUMN revoked_at;
DROP TABLE invitations;
DROP TABLE site_grants;
DROP TABLE service_accounts;
DROP TABLE memberships;
DROP FUNCTION memberships_keep_owner();
DROP TRIGGER orgs_create_policy ON orgs;
DROP FUNCTION orgs_create_policy();
DROP TABLE org_policies;
ALTER TABLE sites DROP COLUMN visitor_log_enabled;
ALTER TABLE sites DROP CONSTRAINT sites_org_id_id_key;
ALTER TABLE orgs DROP COLUMN slug;
DROP TABLE login_attempts;
DROP TABLE session_org_activity;
DROP TABLE sessions;
DROP TABLE recovery_codes;
DROP TABLE webauthn_credentials;
DROP TABLE users;
