-- +goose Up
-- write_without_confirmation (MCP concept §6.7, §12.7): the service account's MCP calls skip T1 confirmations (never
-- T2 approvals). Set only by an owner with a fresh sign-in, audited. Old pods ignore the column.
ALTER TABLE service_accounts ADD COLUMN write_without_confirmation boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE service_accounts DROP COLUMN write_without_confirmation;
