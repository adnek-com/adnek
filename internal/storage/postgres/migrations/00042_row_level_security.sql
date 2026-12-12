-- +goose Up
-- Postgres row-level security as defence in depth for tenant tables.
--
-- The app scopes a pooled connection with set_config('adnek.org_id', …) before each use (storage/postgres
-- scopeConn): to the org of an org-bound credential (personal, service and OAuth tokens, MCP) or to the org in the path
-- of an /api/v1/orgs/{org_id}/… route for browser sessions. Scoped, a query sees and writes only rows of that org,
-- so a missing org_id filter in one query cannot leak another tenant's rows.
--
-- Unscoped ('' or unset) sees everything: browser sessions outside org routes (they span the user's orgs), the
-- background jobs and migrations. That is the deliberate bypass; a fail-closed policy for every request is the
-- upgrade path once every request path carries a tenant.
--
-- Superusers (the default POSTGRES_USER of the Docker image) and BYPASSRLS roles skip every policy. So scoped work
-- runs as the role adnek_app (no superuser, no BYPASSRLS, DML only): the app switches a scoped connection to it with
-- set_config('role', 'adnek_app') and back for unscoped work. FORCE applies the policies to a non-superuser table
-- owner too (managed Postgres, where the role cannot be created: then the owner itself is restricted).
-- +goose StatementBegin
CREATE FUNCTION adnek_tenant_ok(row_org integer) RETURNS boolean LANGUAGE sql STABLE PARALLEL SAFE AS $$
    SELECT CASE COALESCE(current_setting('adnek.org_id', true), '')
        WHEN '' THEN true
        ELSE row_org IS NOT DISTINCT FROM current_setting('adnek.org_id', true)::integer
    END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'adnek_app') THEN
        BEGIN
            CREATE ROLE adnek_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'role adnek_app not created (no CREATEROLE): row-level security relies on the app user not being a superuser';
            RETURN;
        END;
    END IF;
    IF NOT pg_has_role(current_user, 'adnek_app', 'MEMBER') THEN
        EXECUTE format('GRANT adnek_app TO %I', current_user);
    END IF;
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO adnek_app', current_schema());
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO adnek_app', current_schema());
    EXECUTE format('GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %I TO adnek_app', current_schema());
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO adnek_app', current_schema());
    EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO adnek_app', current_schema());
END $$;
-- +goose StatementEnd

ALTER TABLE sites ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON sites USING (adnek_tenant_ok(org_id));
ALTER TABLE goals ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON goals USING (adnek_tenant_ok(org_id));
ALTER TABLE segments ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON segments USING (adnek_tenant_ok(org_id));
ALTER TABLE funnels ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON funnels USING (adnek_tenant_ok(org_id));
ALTER TABLE dashboards ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON dashboards USING (adnek_tenant_ok(org_id));
ALTER TABLE dashboard_shares ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON dashboard_shares USING (adnek_tenant_ok(org_id));
ALTER TABLE custom_reports ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON custom_reports USING (adnek_tenant_ok(org_id));
ALTER TABLE custom_dimensions ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON custom_dimensions USING (adnek_tenant_ok(org_id));
ALTER TABLE annotations ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON annotations USING (adnek_tenant_ok(org_id));
ALTER TABLE alerts ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON alerts USING (adnek_tenant_ok(org_id));
ALTER TABLE scheduled_reports ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON scheduled_reports USING (adnek_tenant_ok(org_id));
ALTER TABLE notification_channels ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON notification_channels USING (adnek_tenant_ok(org_id));
ALTER TABLE notification_deliveries ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON notification_deliveries USING (adnek_tenant_ok(org_id));
ALTER TABLE event_webhooks ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON event_webhooks USING (adnek_tenant_ok(org_id));
ALTER TABLE api_tokens ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON api_tokens USING (adnek_tenant_ok(org_id));
ALTER TABLE service_accounts ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON service_accounts USING (adnek_tenant_ok(org_id));
ALTER TABLE memberships ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON memberships USING (adnek_tenant_ok(org_id));
ALTER TABLE site_grants ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON site_grants USING (adnek_tenant_ok(org_id));
ALTER TABLE invitations ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON invitations USING (adnek_tenant_ok(org_id));
ALTER TABLE org_policies ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON org_policies USING (adnek_tenant_ok(org_id));
ALTER TABLE sso_connections ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON sso_connections USING (adnek_tenant_ok(org_id));
ALTER TABLE org_domains ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON org_domains USING (adnek_tenant_ok(org_id));
ALTER TABLE site_groups ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON site_groups USING (adnek_tenant_ok(org_id));
ALTER TABLE site_group_members ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON site_group_members USING (adnek_tenant_ok(org_id));
ALTER TABLE site_rollups ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON site_rollups USING (adnek_tenant_ok(org_id));

-- Audit events: reads, updates and deletes are scoped; inserts always succeed (an audit row is never lost, and
-- instance events have no org).
ALTER TABLE audit_events ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON audit_events USING (adnek_tenant_ok(org_id)) WITH CHECK (true);

-- +goose Down
-- The role is cluster-wide (other databases may use it): only this database's grants go.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'adnek_app') THEN
        EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I REVOKE ALL ON TABLES FROM adnek_app', current_schema());
        EXECUTE format('ALTER DEFAULT PRIVILEGES IN SCHEMA %I REVOKE ALL ON SEQUENCES FROM adnek_app', current_schema());
        EXECUTE format('REVOKE ALL ON ALL TABLES IN SCHEMA %I FROM adnek_app', current_schema());
        EXECUTE format('REVOKE ALL ON ALL SEQUENCES IN SCHEMA %I FROM adnek_app', current_schema());
        EXECUTE format('REVOKE USAGE ON SCHEMA %I FROM adnek_app', current_schema());
    END IF;
END $$;
-- +goose StatementEnd
DROP POLICY tenant ON audit_events;
ALTER TABLE audit_events NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON sites;
ALTER TABLE sites NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON goals;
ALTER TABLE goals NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON segments;
ALTER TABLE segments NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON funnels;
ALTER TABLE funnels NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON dashboards;
ALTER TABLE dashboards NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON dashboard_shares;
ALTER TABLE dashboard_shares NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON custom_reports;
ALTER TABLE custom_reports NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON custom_dimensions;
ALTER TABLE custom_dimensions NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON annotations;
ALTER TABLE annotations NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON alerts;
ALTER TABLE alerts NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON scheduled_reports;
ALTER TABLE scheduled_reports NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON notification_channels;
ALTER TABLE notification_channels NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON notification_deliveries;
ALTER TABLE notification_deliveries NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON event_webhooks;
ALTER TABLE event_webhooks NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON api_tokens;
ALTER TABLE api_tokens NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON service_accounts;
ALTER TABLE service_accounts NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON memberships;
ALTER TABLE memberships NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON site_grants;
ALTER TABLE site_grants NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON invitations;
ALTER TABLE invitations NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON org_policies;
ALTER TABLE org_policies NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON sso_connections;
ALTER TABLE sso_connections NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON org_domains;
ALTER TABLE org_domains NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON site_groups;
ALTER TABLE site_groups NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON site_group_members;
ALTER TABLE site_group_members NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP POLICY tenant ON site_rollups;
ALTER TABLE site_rollups NO FORCE ROW LEVEL SECURITY, DISABLE ROW LEVEL SECURITY;
DROP FUNCTION adnek_tenant_ok(integer);
