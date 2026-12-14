-- +goose Up
-- MCP approvals and agent proposals (MCP concept §6.7 T2, §7 propose). A row is either one change an MCP client asked
-- for (kind change: a T2 tool call, or a T1 call under write_mode propose) or an agent's proposal (kind proposal:
-- title, rationale and evidence as plain text, optionally changes). changes holds the /api/v1 requests the write
-- tools resolved them to (method, path, body; field allowlist applied) and adnek's own diff of each; they run on
-- approval with the rights of the requester and the approver together. The requester is the credential (cred_type,
-- cred_id) of its user or service account; rationale and evidence are untrusted text written by the client. Open
-- rows expire (expires_at); the status changes to expired when it is next read. Old pods neither read nor write it.
CREATE TABLE pending_approvals (
    id                 text PRIMARY KEY CHECK (length(id) BETWEEN 16 AND 64),
    org_id             integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    kind               text NOT NULL CHECK (kind IN ('change', 'proposal')),
    status             text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'approved', 'denied', 'expired', 'failed')),
    cred_type          text NOT NULL CHECK (length(cred_type) <= 32),
    cred_id            bigint NOT NULL,
    user_id            bigint REFERENCES users ON DELETE CASCADE,
    service_account_id bigint REFERENCES service_accounts ON DELETE CASCADE,
    client_id          text NOT NULL DEFAULT '' CHECK (length(client_id) <= 2048),
    title              text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    rationale          text NOT NULL DEFAULT '' CHECK (length(rationale) <= 4000),
    evidence           jsonb NOT NULL DEFAULT '[]',
    changes            jsonb NOT NULL DEFAULT '[]',
    destructive        boolean NOT NULL DEFAULT false,
    result             jsonb,
    error              text NOT NULL DEFAULT '' CHECK (length(error) <= 1000),
    decided_by         bigint REFERENCES users ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    expires_at         timestamptz NOT NULL,
    decided_at         timestamptz,
    CHECK (user_id IS NOT NULL OR service_account_id IS NOT NULL)
);
CREATE INDEX pending_approvals_org ON pending_approvals (org_id, status, created_at DESC);
CREATE INDEX pending_approvals_cred ON pending_approvals (cred_type, cred_id, status);
ALTER TABLE pending_approvals ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON pending_approvals USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE pending_approvals;
