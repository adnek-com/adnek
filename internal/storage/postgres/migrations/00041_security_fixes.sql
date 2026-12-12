-- +goose Up
-- Security review fixes.
--
-- SEC-02: sessions.aal_from_idp marks an AAL 2 that rests on the SSO connection's word (IdP evidence or the owner's
-- "trust" setting). It counts only for the org of that connection; an adnek factor (TOTP, passkey) clears it.
-- Existing SSO sessions at AAL 2 are marked (at worst a one-time step-up).
ALTER TABLE sessions ADD COLUMN aal_from_idp boolean NOT NULL DEFAULT false;
UPDATE sessions SET aal_from_idp = true WHERE auth_method = 'sso' AND aal >= 2;

-- SEC-06: every deleted site (directly, or with its org) is queued here in the same transaction; the worker deletes
-- its ClickHouse rows and removes the entry, retrying until it succeeds. The retention sweep also queues site ids
-- that still have events in ClickHouse but no longer exist here.
CREATE TABLE pending_site_deletions (
    org_id       integer     NOT NULL,
    site_id      integer     NOT NULL,
    requested_at timestamptz NOT NULL DEFAULT now(),
    attempts     integer     NOT NULL DEFAULT 0,
    last_error   text        NOT NULL DEFAULT '',
    PRIMARY KEY (org_id, site_id)
);

-- +goose StatementBegin
CREATE FUNCTION queue_site_deletion() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO pending_site_deletions (org_id, site_id) VALUES (OLD.org_id, OLD.id) ON CONFLICT DO NOTHING;
    RETURN OLD;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sites_queue_deletion AFTER DELETE ON sites FOR EACH ROW EXECUTE FUNCTION queue_site_deletion();

-- +goose Down
DROP TRIGGER sites_queue_deletion ON sites;
DROP FUNCTION queue_site_deletion();
DROP TABLE pending_site_deletions;
ALTER TABLE sessions DROP COLUMN aal_from_idp;
