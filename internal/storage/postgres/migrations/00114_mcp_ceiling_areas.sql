-- +goose Up
-- The MCP scope ceiling takes only the permissions of its areas in the UI (authz.MCPCeilingAreas); the API accepted any
-- permission before. Others are dropped, which only narrows what runs over MCP, so a policy that held them can be saved
-- again from the UI.
UPDATE org_policies SET mcp_scope_ceiling = ARRAY(
    SELECT c FROM unnest(mcp_scope_ceiling) c
    WHERE c IN ('stats:read', 'visits:read', 'config:write', 'sites:create', 'sites:manage', 'alerts:write', 'members:read', 'audit:read'))
WHERE NOT mcp_scope_ceiling <@ '{stats:read,visits:read,config:write,sites:create,sites:manage,alerts:write,members:read,audit:read}'::text[];

-- +goose Down
-- Nothing to undo: the dropped permissions are gone, and the ceiling is valid either way.
SELECT 1;
