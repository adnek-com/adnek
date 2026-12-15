-- +goose Up
-- An approval is stale when, at the moment a person approves it, one of its changes no longer plans to the diff that
-- was requested (what it would change was changed or removed since): nothing runs and the requester may ask again.
-- Old pods never write the status; reading it they show it as an unknown status.
ALTER TABLE pending_approvals DROP CONSTRAINT pending_approvals_status_check,
    ADD CONSTRAINT pending_approvals_status_check CHECK (status IN ('open', 'approved', 'denied', 'expired', 'failed', 'stale'));

-- +goose Down
UPDATE pending_approvals SET status = 'denied' WHERE status = 'stale';
ALTER TABLE pending_approvals DROP CONSTRAINT pending_approvals_status_check,
    ADD CONSTRAINT pending_approvals_status_check CHECK (status IN ('open', 'approved', 'denied', 'expired', 'failed'));
