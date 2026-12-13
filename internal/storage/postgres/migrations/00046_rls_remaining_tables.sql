-- +goose Up
-- Row-level security for the last tables with an org_id (SEC-05 follow-up to 00042/00044): OAuth grants, the
-- deleted-site queue and per-org session activity. Same tenant policy, fail-closed without a scope.
--
-- Who reaches them in which scope: the token endpoint and resource servers resolve an OAuth token to its grant's org
-- through adnek_oauth_token_org and then work scoped to that org (redeeming a code: the code's org); /me lists and
-- revokes the user's own grants across orgs keyed by the user id (like /me personal tokens); the cleanup job runs
-- in system scope. The deleted-site queue is written by the sites delete trigger (now independent of the caller's
-- scope, like the 00044 invariant triggers) and drained by the retention job in system scope. Session activity is
-- written by an authorized request scoped to that org and read while the session is authenticated, before any org
-- is known, through adnek_session_org_activity.
ALTER TABLE oauth_grants ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON oauth_grants USING (adnek_tenant_ok(org_id));
ALTER TABLE pending_site_deletions ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON pending_site_deletions USING (adnek_tenant_ok(org_id));
ALTER TABLE session_org_activity ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON session_org_activity USING (adnek_tenant_ok(org_id));

-- OAuth access or refresh token (adko_, adkr_; SHA-256) to its grant's org; token and grant are then read scoped to it.
-- +goose StatementBegin
CREATE FUNCTION adnek_oauth_token_org(hash bytea) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT g.org_id INTO r FROM oauth_tokens t JOIN oauth_grants g ON g.id = t.grant_id WHERE t.token_hash = hash;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- A session's activity in each of its orgs (per-org idle timeout), keyed by the session the cookie resolved to.
-- +goose StatementBegin
CREATE FUNCTION adnek_session_org_activity(sid bigint) RETURNS SETOF session_org_activity LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM session_org_activity WHERE session_id = sid;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd

-- Invariant trigger: every deleted site is queued, whatever the caller's scope (an org deleted with its sites).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_site_deletion() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    INSERT INTO pending_site_deletions (org_id, site_id) VALUES (OLD.org_id, OLD.id) ON CONFLICT DO NOTHING;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN OLD;
END $$;
-- +goose StatementEnd

-- Definer rights, pinned search_path, owned by adnek_system when it exists (as in 00044).
-- +goose StatementBegin
DO $$
DECLARE
    f regprocedure;
    sys boolean := COALESCE((SELECT pg_has_role(current_user, oid, 'MEMBER') FROM pg_roles WHERE rolname = 'adnek_system'), false);
BEGIN
    IF sys THEN
        EXECUTE format('GRANT CREATE ON SCHEMA %I TO adnek_system', current_schema());
    END IF;
    FOR f IN SELECT p.oid::regprocedure FROM pg_proc p
        WHERE p.pronamespace = current_schema()::regnamespace
          AND p.proname IN ('adnek_oauth_token_org', 'adnek_session_org_activity', 'queue_site_deletion')
    LOOP
        EXECUTE format('ALTER FUNCTION %s SECURITY DEFINER SET search_path = %I, pg_temp', f, current_schema());
        IF sys THEN
            EXECUTE format('ALTER FUNCTION %s OWNER TO adnek_system', f);
        END IF;
    END LOOP;
    IF sys THEN
        EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM adnek_system', current_schema());
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION adnek_session_org_activity(bigint);
DROP FUNCTION adnek_oauth_token_org(bytea);
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'adnek_system') THEN
        EXECUTE format('ALTER FUNCTION queue_site_deletion() OWNER TO %I', current_user);
    END IF;
END $$;
-- +goose StatementEnd
ALTER FUNCTION queue_site_deletion() SECURITY INVOKER RESET ALL;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION queue_site_deletion() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO pending_site_deletions (org_id, site_id) VALUES (OLD.org_id, OLD.id) ON CONFLICT DO NOTHING;
    RETURN OLD;
END $$;
-- +goose StatementEnd
DROP POLICY tenant ON session_org_activity;
ALTER TABLE session_org_activity NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON pending_site_deletions;
ALTER TABLE pending_site_deletions NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON oauth_grants;
ALTER TABLE oauth_grants NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
