-- +goose Up
-- App store server notifications (internal/storenotify): one endpoint per app and store, addressed by a secret token
-- in its URL (only the token's SHA-256 is stored), and what was processed: notification ids (30 days, so a resent
-- notification counts once) and running free trials of App Store subscriptions (a year, so the first renewal after a
-- trial counts as its conversion).
CREATE TABLE store_endpoints (
    org_id           integer NOT NULL,
    site_id          integer NOT NULL,
    store            text NOT NULL CHECK (store IN ('apple', 'google')),
    hash             text NOT NULL UNIQUE CHECK (length(hash) = 64),
    enabled          boolean NOT NULL DEFAULT true,
    service_account  text NOT NULL DEFAULT '' CHECK (length(service_account) <= 320),
    created_at       timestamptz NOT NULL DEFAULT now(),
    last_received_at timestamptz,
    PRIMARY KEY (site_id, store),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
ALTER TABLE store_endpoints ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON store_endpoints USING (adnek_tenant_ok(org_id));

CREATE TABLE store_notifications (
    org_id      integer NOT NULL,
    site_id     integer NOT NULL,
    store       text NOT NULL,
    key         text NOT NULL CHECK (length(key) BETWEEN 1 AND 200),
    trial       boolean NOT NULL DEFAULT false,
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site_id, store, key),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX store_notifications_received ON store_notifications (received_at);
ALTER TABLE store_notifications ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON store_notifications USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE store_notifications;
DROP TABLE store_endpoints;
