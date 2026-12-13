-- +goose Up
-- Publishable keys (adkw_…, docs/tracking/server-side.md): public keys of one website or app each, several active at
-- once, for browsers and apps on POST /api/v1/ingest/events and /api/event. Only the SHA-256 of a key is stored; the
-- collector keeps the active ones in its site registry. accept_without_key is the site's kill switch: off, events
-- without a key or ingest token are dropped (reason no_key). Old pods neither read nor write the table, and their
-- privacy updates leave the new column alone (default true keeps every existing site accepting events as before).
CREATE TABLE site_keys (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id          integer NOT NULL,
    site_id         integer NOT NULL,
    name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    hash            text NOT NULL UNIQUE CHECK (length(hash) = 64),
    last4           text NOT NULL CHECK (length(last4) = 4),
    allowed_origins text[] NOT NULL DEFAULT '{}' CHECK (cardinality(allowed_origins) <= 20),
    created_by      bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at    timestamptz,
    revoked_at      timestamptz,
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX site_keys_site ON site_keys (site_id, id);
ALTER TABLE site_keys ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON site_keys USING (adnek_tenant_ok(org_id));

ALTER TABLE sites ADD COLUMN accept_without_key boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE sites DROP COLUMN accept_without_key;
DROP TABLE site_keys;
