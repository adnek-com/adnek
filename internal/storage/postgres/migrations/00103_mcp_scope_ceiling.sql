-- +goose Up
-- The org's MCP scope ceiling: everything that runs over MCP (OAuth grants, personal and service tokens, stdio) must
-- be covered by these permissions (authz.Covers). Visitor data over MCP is visits:read in the ceiling. It replaces
-- mcp_write_enabled: the default is aggregated reports only, orgs with MCP writes on keep the scope those writes
-- needed (config:write, the bundle with annotations:write).
ALTER TABLE org_policies ADD COLUMN mcp_scope_ceiling text[] NOT NULL DEFAULT '{stats:read}';
UPDATE org_policies SET mcp_scope_ceiling = '{stats:read,config:write}' WHERE mcp_write_enabled;

-- mcp_write_enabled stays one release for old pods during a rollout, kept in step with the ceiling both ways (new pods
-- write only the ceiling, old pods only the flag). Drop the column and the trigger in the next release.
-- +goose StatementBegin
CREATE FUNCTION org_policies_mcp_write_sync() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.mcp_scope_ceiling IS DISTINCT FROM OLD.mcp_scope_ceiling THEN
        NEW.mcp_write_enabled := NEW.mcp_scope_ceiling && '{config:write,annotations:write}'::text[];
    ELSIF NEW.mcp_write_enabled AND NOT OLD.mcp_write_enabled THEN
        NEW.mcp_scope_ceiling := array_append(array_remove(NEW.mcp_scope_ceiling, 'config:write'), 'config:write');
    ELSIF OLD.mcp_write_enabled AND NOT NEW.mcp_write_enabled THEN
        NEW.mcp_scope_ceiling := ARRAY(SELECT c FROM unnest(NEW.mcp_scope_ceiling) c WHERE c NOT IN
            ('config:write', 'goals:write', 'funnels:write', 'segments:write', 'dashboards:write', 'annotations:write'));
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER org_policies_mcp_write_sync BEFORE UPDATE ON org_policies
    FOR EACH ROW EXECUTE FUNCTION org_policies_mcp_write_sync();

-- +goose Down
DROP TRIGGER org_policies_mcp_write_sync ON org_policies;
DROP FUNCTION org_policies_mcp_write_sync();
ALTER TABLE org_policies DROP COLUMN mcp_scope_ceiling;
