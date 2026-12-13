-- +goose Up
-- Row-level security for oauth_codes (SEC-05 follow-up to 00046): same tenant policy, fail-closed without a scope.
--
-- Who reaches it in which scope: the consent stores a code scoped to the org the user chose; the token endpoint
-- resolves a code to its org through adnek_oauth_code_org and then reads, redeems or (on reuse) revokes scoped to
-- that org; the cleanup job runs in system scope.
ALTER TABLE oauth_codes ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON oauth_codes USING (adnek_tenant_ok(org_id));

-- Authorization code (SHA-256) to its org; the code is then read scoped to it.
-- +goose StatementBegin
CREATE FUNCTION adnek_oauth_code_org(hash bytea) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT org_id INTO r FROM oauth_codes WHERE code_hash = hash;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- Definer rights, pinned search_path, owned by adnek_system when it exists (as in 00044).
-- +goose StatementBegin
DO $$
DECLARE
    sys boolean := COALESCE((SELECT pg_has_role(current_user, oid, 'MEMBER') FROM pg_roles WHERE rolname = 'adnek_system'), false);
BEGIN
    EXECUTE format('ALTER FUNCTION adnek_oauth_code_org(bytea) SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
    IF sys THEN
        EXECUTE format('GRANT CREATE ON SCHEMA %I TO adnek_system', current_schema());
        ALTER FUNCTION adnek_oauth_code_org(bytea) OWNER TO adnek_system;
        EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM adnek_system', current_schema());
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION adnek_oauth_code_org(bytea);
DROP POLICY tenant ON oauth_codes;
ALTER TABLE oauth_codes NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
