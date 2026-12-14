-- +goose Up
-- Agent identity (MCP concept §5): a service account of kind agent has a group label (an agent group such as
-- "paperclip", visible and revocable as a unit), a supervisor (the member who answers for it and later approves its
-- proposals) and optionally the networks its tokens may be used from. The supervisor is required for new agents by
-- the application; ON DELETE SET NULL keeps the agent when the user is deleted (the UI flags it). Old pods ignore
-- the new columns.
ALTER TABLE service_accounts
    ADD COLUMN agent_group        text NOT NULL DEFAULT '' CHECK (length(agent_group) <= 50),
    ADD COLUMN supervisor_user_id bigint REFERENCES users ON DELETE SET NULL,
    ADD COLUMN allowed_cidrs      cidr[];

-- +goose Down
ALTER TABLE service_accounts DROP COLUMN allowed_cidrs, DROP COLUMN supervisor_user_id, DROP COLUMN agent_group;
