-- +goose Up
-- Event webhook kind refund (internal/notify): a refund booked against a stored order. An old pod ignores the unknown
-- webhook kind.
ALTER TABLE event_webhooks DROP CONSTRAINT event_webhooks_events_check;
ALTER TABLE event_webhooks ADD CONSTRAINT event_webhooks_events_check
    CHECK (cardinality(events) BETWEEN 1 AND 4 AND events <@ ARRAY['goal', 'order', 'error_group', 'refund']);
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test', 'goal', 'order', 'error_group', 'refund'));

-- +goose Down
DELETE FROM notification_deliveries WHERE event = 'refund';
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test', 'goal', 'order', 'error_group'));
DELETE FROM event_webhooks WHERE events = ARRAY['refund'];
UPDATE event_webhooks SET events = array_remove(events, 'refund');
ALTER TABLE event_webhooks DROP CONSTRAINT event_webhooks_events_check;
ALTER TABLE event_webhooks ADD CONSTRAINT event_webhooks_events_check
    CHECK (cardinality(events) BETWEEN 1 AND 3 AND events <@ ARRAY['goal', 'order', 'error_group']);
