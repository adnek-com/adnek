-- +goose Up
-- Data classes no MCP client of the org may read, whatever its credential (MCP concept §6.4): visitor, commerce,
-- error_text. Empty = none denied beyond the MCP scope ceiling.
ALTER TABLE org_policies ADD COLUMN mcp_deny_classes text[] NOT NULL DEFAULT '{}'
    CHECK (mcp_deny_classes <@ '{visitor,commerce,error_text}'::text[]);

-- +goose Down
ALTER TABLE org_policies DROP COLUMN mcp_deny_classes;
