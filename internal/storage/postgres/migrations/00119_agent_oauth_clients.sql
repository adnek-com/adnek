-- +goose Up
-- OAuth client credentials for agents and Enterprise-Managed Authorization (MCP concept §5, P4).
--
-- An agent's OAuth client is an api_tokens row of its service account: the same scopes, sites, restrictions, expiry
-- and revocation as an adks_ token, but it is never presented itself. The agent authenticates at /oauth/token as
-- oauth_client_id, with private_key_jwt against client_jwks (the public keys it registered) or with a client secret
-- whose SHA-256 is token_hash (a random value nobody holds for key-only clients), and gets short-lived access tokens.
-- id_jag_enabled lets an OIDC connection's identity provider issue Identity Assertion JWT Authorization Grants
-- (ID-JAG) for the org's members. Old pods ignore the new columns.
ALTER TABLE api_tokens
    ADD COLUMN oauth_client_id text UNIQUE CHECK (oauth_client_id ~ '^adkc_[A-Za-z0-9]{20,40}$'),
    ADD COLUMN client_jwks     jsonb CHECK (client_jwks IS NULL OR jsonb_typeof(client_jwks -> 'keys') = 'array'),
    ADD CONSTRAINT api_tokens_client_chk CHECK (oauth_client_id IS NOT NULL OR client_jwks IS NULL);

ALTER TABLE sso_connections ADD COLUMN id_jag_enabled boolean NOT NULL DEFAULT false;

-- The org of an agent's OAuth client before any org is known (the token endpoint), 0 if unknown; like adnek_token_org.
-- +goose StatementBegin
CREATE FUNCTION adnek_token_client_org(cid text) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT org_id INTO r FROM api_tokens WHERE oauth_client_id = cid;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- The enabled OIDC connections that accept ID-JAGs from issuer iss, in any org (the token endpoint knows no org yet).
-- +goose StatementBegin
CREATE FUNCTION adnek_id_jag_connections(iss text) RETURNS bigint[] LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r bigint[];
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT COALESCE(array_agg(id ORDER BY id), '{}') INTO r FROM sso_connections
    WHERE issuer = iss AND type = 'oidc' AND enabled AND id_jag_enabled;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- Definer rights, pinned search_path, owned by adnek_system when it exists (as in 00047).
-- +goose StatementBegin
DO $$
DECLARE
    sys boolean := COALESCE((SELECT pg_has_role(current_user, oid, 'MEMBER') FROM pg_roles WHERE rolname = 'adnek_system'), false);
BEGIN
    EXECUTE format('ALTER FUNCTION adnek_token_client_org(text) SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
    EXECUTE format('ALTER FUNCTION adnek_id_jag_connections(text) SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
    IF sys THEN
        EXECUTE format('GRANT CREATE ON SCHEMA %I TO adnek_system', current_schema());
        ALTER FUNCTION adnek_token_client_org(text) OWNER TO adnek_system;
        ALTER FUNCTION adnek_id_jag_connections(text) OWNER TO adnek_system;
        EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM adnek_system', current_schema());
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION adnek_id_jag_connections(text);
DROP FUNCTION adnek_token_client_org(text);
ALTER TABLE sso_connections DROP COLUMN id_jag_enabled;
ALTER TABLE api_tokens DROP CONSTRAINT api_tokens_client_chk, DROP COLUMN client_jwks, DROP COLUMN oauth_client_id;
