-- +goose Up
-- The org's MCP write policy: MCP write tools (create_annotation) are listed and callable only while an
-- owner turned this on, for every client type (OAuth grants, personal and service tokens). Off by default.
ALTER TABLE org_policies ADD COLUMN mcp_write_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE org_policies DROP COLUMN mcp_write_enabled;
