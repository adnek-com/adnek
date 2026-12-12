-- +goose Up
-- Event webhooks: a site posts to a notification channel when a goal is reached
-- or an order comes in. Deliveries share the alerts' outbox; idempotency_key makes the ingest worker's insert of
-- a redelivered batch a no-op (one row per webhook and event).
CREATE TABLE event_webhooks (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id             integer NOT NULL,
    site_id            integer NOT NULL,
    channel_id         bigint NOT NULL REFERENCES notification_channels ON DELETE CASCADE,
    events             text[] NOT NULL CHECK (cardinality(events) BETWEEN 1 AND 2 AND events <@ ARRAY['goal', 'order']),
    goal_ids           bigint[] NOT NULL DEFAULT '{}' CHECK (cardinality(goal_ids) <= 100),
    enabled            boolean NOT NULL DEFAULT true,
    created_by_user_id bigint REFERENCES users ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE,
    UNIQUE (site_id, channel_id)
);
CREATE INDEX event_webhooks_org_site_idx ON event_webhooks (org_id, site_id);

ALTER TABLE notification_deliveries
    ADD COLUMN webhook_id      bigint REFERENCES event_webhooks ON DELETE CASCADE,
    ADD COLUMN idempotency_key text;
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test', 'goal', 'order'));
CREATE UNIQUE INDEX notification_deliveries_idem_idx ON notification_deliveries (webhook_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX notification_deliveries_webhook_idx ON notification_deliveries (webhook_id, created_at DESC)
    WHERE webhook_id IS NOT NULL;

-- +goose Down
DROP INDEX notification_deliveries_webhook_idx;
DROP INDEX notification_deliveries_idem_idx;
DELETE FROM notification_deliveries WHERE event IN ('goal', 'order') OR webhook_id IS NOT NULL;
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test'));
ALTER TABLE notification_deliveries DROP COLUMN idempotency_key, DROP COLUMN webhook_id;
DROP TABLE event_webhooks;
