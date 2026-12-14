-- The row-level security roles (migrations 00042, 00044), set up idempotently before and after every migration run
-- (Migrate), so they also work when they come later than the database's first migration or were created another way:
--
--   - adnek_app and adnek_system created here when the migrating user may (CREATEROLE), as 00042/00044 do;
--   - created by an operator (CloudNativePG managed roles, a DBA) after the first install: granted, used from the
--     next `adnek migrate` on;
--   - PostgreSQL 16+ grants a role created with CREATEROLE to its creator with ADMIN only, not SET: SET is added,
--     or the app could not switch to adnek_app and the owner change to adnek_system fails.
--
-- Never fails a migration: what the user may not do is skipped with a NOTICE (the startup warning tells the rest).
DO $$
DECLARE
    pg16 boolean := current_setting('server_version_num')::int >= 160000;
    r text;
    can_set boolean;
    f regprocedure;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtext('adnek_roles'));
    FOREACH r IN ARRAY ARRAY['adnek_app', 'adnek_system'] LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = r) THEN
            BEGIN
                EXECUTE format('CREATE ROLE %I NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT', r);
            EXCEPTION WHEN insufficient_privilege THEN
                CONTINUE;
            END;
        END IF;
        BEGIN
            IF NOT pg_has_role(current_user, r, 'MEMBER') THEN
                EXECUTE format('GRANT %I TO %I', r, current_user);
            ELSIF pg16 THEN
                -- Evaluated only on 16+: older versions do not know the privilege SET (MEMBER implies it there).
                IF NOT pg_has_role(current_user, r, 'SET') THEN
                    EXECUTE format('GRANT %I TO %I WITH SET TRUE', r, current_user);
                END IF;
            END IF;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'role % exists but cannot be granted to %: grant it (with SET) as a superuser', r, current_user;
            CONTINUE;
        END;
        -- DML on every table and sequence, now and later (the tables are the migrating user's).
        IF EXISTS (SELECT 1 FROM pg_class c WHERE c.relnamespace = current_schema()::regnamespace
                   AND c.relkind IN ('r', 'p') AND NOT has_table_privilege(r, c.oid, 'DELETE')) THEN
            EXECUTE format('GRANT USAGE ON SCHEMA %I TO %I', current_schema(), r);
            EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO %I', current_schema(), r);
            EXECUTE format('GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %I TO %I', current_schema(), r);
            EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %I', current_schema(), r);
            EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO %I', current_schema(), r);
        END IF;
    END LOOP;

    -- The pre-org lookups and invariant triggers (every SECURITY DEFINER function of the schema) belong to
    -- adnek_system, so they do not run with the owner's rights (00044, 00046, 00047).
    can_set := COALESCE((SELECT CASE WHEN pg16 THEN pg_has_role(current_user, oid, 'SET') ELSE pg_has_role(current_user, oid, 'MEMBER') END
                         FROM pg_roles WHERE rolname = 'adnek_system'), false);
    IF can_set AND EXISTS (SELECT 1 FROM pg_proc p WHERE p.pronamespace = current_schema()::regnamespace AND p.prosecdef
                           AND pg_get_userbyid(p.proowner) <> 'adnek_system') THEN
        BEGIN
            EXECUTE format('GRANT CREATE ON SCHEMA %I TO adnek_system', current_schema());
            FOR f IN SELECT p.oid::regprocedure FROM pg_proc p
                WHERE p.pronamespace = current_schema()::regnamespace AND p.prosecdef
                  AND pg_get_userbyid(p.proowner) <> 'adnek_system'
            LOOP
                EXECUTE format('ALTER FUNCTION %s OWNER TO adnek_system', f);
            END LOOP;
            EXECUTE format('REVOKE CREATE ON SCHEMA %I FROM adnek_system', current_schema());
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'the pre-org functions cannot be given to adnek_system: %', SQLERRM;
        END;
    END IF;
END $$;
