-- +goose Up
-- Row-level security, fail-closed stage (SEC-05; 00042 was the fail-open one).
--
-- adnek.org_id now has three states: '' or unset sees no tenant rows at all, '<org id>' sees that org, '*' sees every
-- org. The app sets '*' only for system work (background jobs, admin commands, migrations; storage/postgres
-- scopeConn), never for a request: a request is scoped to the one org it was authorized on, so a query that forgets
-- its org filter, or runs before the request knows its org, finds nothing.
--
-- Lookups that must run before the org is known (credential to principal, invitation and share tokens, the user's
-- orgs, a site's or resource's org, SSO before sign-in) go through the SECURITY DEFINER functions below. Each returns
-- only the rows of the key it is given; it sees every org by setting '*' for its own query and restoring the
-- caller's scope (a function SET clause would need superuser for a custom setting, which managed Postgres does not
-- give). They are owned by the role adnek_system (NOLOGIN, no superuser, no BYPASSRLS, DML only) when it can be
-- created, else by the migrating user. The invariant triggers on orgs and memberships do the same, so creating an
-- org or removing a user does not depend on the caller's scope.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_tenant_ok(row_org integer) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
    SELECT CASE COALESCE(current_setting('adnek.org_id', true), '')
        WHEN '' THEN false
        WHEN '*' THEN true
        ELSE row_org = current_setting('adnek.org_id', true)::integer
    END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'adnek_system') THEN
        BEGIN
            CREATE ROLE adnek_system NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'role adnek_system not created (no CREATEROLE): the pre-org functions are owned by %', current_user;
            RETURN;
        END;
    END IF;
    IF NOT pg_has_role(current_user, 'adnek_system', 'MEMBER') THEN
        BEGIN
            EXECUTE format('GRANT adnek_system TO %I', current_user);
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'role adnek_system cannot be granted to %: the pre-org functions stay owned by %', current_user, current_user;
            RETURN;
        END;
    END IF;
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO adnek_system', current_schema());
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO adnek_system', current_schema());
    EXECUTE format('GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %I TO adnek_system', current_schema());
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO adnek_system', current_schema());
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO adnek_system', current_schema());
END $$;
-- +goose StatementEnd

-- The pre-org lookups. Each: prev := the caller's scope; '*' for the one query; prev again.
-- Site to org: a request on /sites/{id} or with site_ids learns the org from the site.
-- +goose StatementBegin
CREATE FUNCTION adnek_sites_by_ids(ids integer[]) RETURNS SETOF sites LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM sites WHERE id = ANY(ids);
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd

-- The org of a resource addressed by id in a request path (/dashboards/{id}, /segments/{id}, …): the request is
-- then scoped to that org before the resource itself is read. Unknown kinds and ids are NULL.
-- +goose StatementBegin
CREATE FUNCTION adnek_resource_org(kind text, rid bigint) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    r := CASE kind
        WHEN 'site' THEN (SELECT org_id FROM sites WHERE id = rid)
        WHEN 'dashboard' THEN (SELECT org_id FROM dashboards WHERE id = rid)
        WHEN 'segment' THEN (SELECT org_id FROM segments WHERE id = rid)
        WHEN 'annotation' THEN (SELECT org_id FROM annotations WHERE id = rid)
        WHEN 'custom_report' THEN (SELECT org_id FROM custom_reports WHERE id = rid)
        WHEN 'site_group' THEN (SELECT org_id FROM site_groups WHERE id = rid)
    END;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- Bearer token (adkp_, adks_, adk_) to its org; the token itself is then read scoped to that org.
-- +goose StatementBegin
CREATE FUNCTION adnek_token_org(hash text) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT org_id INTO r FROM api_tokens WHERE token_hash = hash;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- Invitation link (the token hash is the credential).
-- +goose StatementBegin
CREATE FUNCTION adnek_invitation_by_hash(hash bytea) RETURNS SETOF invitations LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM invitations WHERE token_hash = hash;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd

-- Public dashboard link: an active share (not revoked, not expired), marked used.
-- +goose StatementBegin
CREATE FUNCTION adnek_share_by_token(hash text) RETURNS SETOF dashboard_shares LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY UPDATE dashboard_shares SET last_used_at = now()
        WHERE token_hash = hash AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())
        RETURNING *;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd

-- A user's orgs (me_orgs), site grants and the policies of those orgs: a session's principal spans its orgs.
-- +goose StatementBegin
CREATE FUNCTION adnek_user_memberships(uid bigint) RETURNS SETOF memberships LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM memberships WHERE user_id = uid;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION adnek_user_site_grants(uid bigint) RETURNS SETOF site_grants LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM site_grants WHERE user_id = uid;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION adnek_user_org_policies(uid bigint) RETURNS SETOF org_policies LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT p.* FROM org_policies p JOIN memberships m ON m.org_id = p.org_id WHERE m.user_id = uid;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd

-- SSO before sign-in: which org verified an email domain, a connection's org, whether any connection is enabled.
-- +goose StatementBegin
CREATE FUNCTION adnek_verified_domain_org(d text) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT org_id INTO r FROM org_domains WHERE domain = d AND verified_at IS NOT NULL;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION adnek_sso_connection_org(cid bigint) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r integer;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    SELECT org_id INTO r FROM sso_connections WHERE id = cid;
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE FUNCTION adnek_any_sso_enabled() RETURNS boolean LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); r boolean;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    r := EXISTS (SELECT 1 FROM sso_connections WHERE enabled);
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN r;
END $$;
-- +goose StatementEnd

-- Invariant triggers: a new org's policy row, and "every org keeps an owner", whatever the caller's scope.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION orgs_create_policy() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    INSERT INTO org_policies (org_id) VALUES (NEW.id);
    PERFORM set_config('adnek.org_id', prev, true);
    RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION memberships_keep_owner() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), ''); orphaned boolean;
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    orphaned := EXISTS (SELECT 1 FROM orgs WHERE id = OLD.org_id)
        AND NOT EXISTS (SELECT 1 FROM memberships WHERE org_id = OLD.org_id AND role = 'owner');
    PERFORM set_config('adnek.org_id', prev, true);
    IF orphaned THEN
        RAISE EXCEPTION 'org % must keep at least one owner', OLD.org_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'memberships_keep_owner';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd

-- The functions above: definer rights, a pinned search_path, owned by adnek_system when it exists (which needs
-- CREATE on the schema only for the moment of the owner change).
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
          AND (p.proname LIKE 'adnek\_%' AND p.proname <> 'adnek_tenant_ok' OR p.proname IN ('orgs_create_policy', 'memberships_keep_owner'))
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
DROP FUNCTION adnek_any_sso_enabled();
DROP FUNCTION adnek_sso_connection_org(bigint);
DROP FUNCTION adnek_verified_domain_org(text);
DROP FUNCTION adnek_user_org_policies(bigint);
DROP FUNCTION adnek_user_site_grants(bigint);
DROP FUNCTION adnek_user_memberships(bigint);
DROP FUNCTION adnek_share_by_token(text);
DROP FUNCTION adnek_invitation_by_hash(bytea);
DROP FUNCTION adnek_token_org(text);
DROP FUNCTION adnek_resource_org(text, bigint);
DROP FUNCTION adnek_sites_by_ids(integer[]);
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'adnek_system') THEN
        EXECUTE format('ALTER FUNCTION orgs_create_policy() OWNER TO %I', current_user);
        EXECUTE format('ALTER FUNCTION memberships_keep_owner() OWNER TO %I', current_user);
        EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I REVOKE ALL ON TABLES FROM adnek_system', current_schema());
        EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I REVOKE ALL ON SEQUENCES FROM adnek_system', current_schema());
        EXECUTE format('REVOKE ALL ON ALL TABLES IN SCHEMA %I FROM adnek_system', current_schema());
        EXECUTE format('REVOKE ALL ON ALL SEQUENCES IN SCHEMA %I FROM adnek_system', current_schema());
        EXECUTE format('REVOKE USAGE ON SCHEMA %I FROM adnek_system', current_schema());
    END IF;
END $$;
-- +goose StatementEnd
ALTER FUNCTION orgs_create_policy() SECURITY INVOKER RESET ALL;
ALTER FUNCTION memberships_keep_owner() SECURITY INVOKER RESET ALL;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION orgs_create_policy() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO org_policies (org_id) VALUES (NEW.id);
    RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION memberships_keep_owner() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM orgs WHERE id = OLD.org_id)
       AND NOT EXISTS (SELECT 1 FROM memberships WHERE org_id = OLD.org_id AND role = 'owner') THEN
        RAISE EXCEPTION 'org % must keep at least one owner', OLD.org_id
            USING ERRCODE = 'check_violation', CONSTRAINT = 'memberships_keep_owner';
    END IF;
    RETURN NULL;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_tenant_ok(row_org integer) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
    SELECT CASE COALESCE(current_setting('adnek.org_id', true), '')
        WHEN '' THEN true
        ELSE row_org IS NOT DISTINCT FROM current_setting('adnek.org_id', true)::integer
    END
$$;
-- +goose StatementEnd
