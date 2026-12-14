-- +goose Up
-- MCP write calls by reference (MCP concept §7 "Konfiguration"): a write tool's client_ref (idempotency key per
-- credential: a repeated call returns the stored result instead of writing again) and every used T1 confirmation
-- (ref confirm:<nonce>, so a confirm_token works once). result is NULL while the call runs. Rows older than 7 days are
-- removed by the next write of the same credential. Old pods neither read nor write the table.
CREATE TABLE mcp_writes (
    org_id     integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    cred_type  text NOT NULL CHECK (length(cred_type) <= 32),
    cred_id    bigint NOT NULL,
    ref        text NOT NULL CHECK (length(ref) BETWEEN 1 AND 200),
    tool       text NOT NULL CHECK (length(tool) <= 64),
    args_hash  text NOT NULL CHECK (length(args_hash) <= 128),
    result     jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, cred_type, cred_id, ref)
);
ALTER TABLE mcp_writes ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON mcp_writes USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE mcp_writes;
