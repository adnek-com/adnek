-- +goose Up
-- Error tracking (adnek-internal design/errors.md §10): the triage state of exception groups, one row per group someone
-- touched (no row: open). The regression of a resolved group is decided when reading (notify, semantic.ErrorGroups):
-- the row stays resolved. ignore_base holds the group's events of the last 90 days when it was ignored, so "ignore
-- until n more events" expires once that count grew by ignore_count. Old pods neither read nor write the table.
CREATE TABLE error_groups (
    org_id              integer NOT NULL,
    site_id             integer NOT NULL,
    fingerprint         text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{16}$'),
    state               text NOT NULL CHECK (state IN ('open', 'resolved', 'ignored')),
    resolved_in_release text NOT NULL DEFAULT '' CHECK (char_length(resolved_in_release) <= 64),
    ignored_until       timestamptz,
    ignore_count        integer NOT NULL DEFAULT 0 CHECK (ignore_count >= 0),
    ignore_base         bigint NOT NULL DEFAULT 0 CHECK (ignore_base >= 0),
    note                text NOT NULL DEFAULT '' CHECK (char_length(note) <= 500),
    updated_by          bigint REFERENCES users ON DELETE SET NULL,
    updated_at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, site_id, fingerprint),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
ALTER TABLE error_groups ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON error_groups USING (adnek_tenant_ok(org_id));

-- Feature errors (the Errors area). The sync trigger of 00062 copies features into modules, so both checks allow it;
-- old pods never write it and read an unknown feature as off.
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions,errors}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions,errors}'::text[]);

-- Alert condition new_error_group and event webhook kind error_group (internal/notify). An old pod evaluates a
-- new_error_group alert as a metric rule that never holds and ignores the unknown webhook kind.
ALTER TABLE alerts DROP CONSTRAINT alerts_condition_check;
ALTER TABLE alerts ADD CONSTRAINT alerts_condition_check
    CHECK (condition IN ('above', 'below', 'change_pct_up', 'change_pct_down', 'tracking_stopped', 'unusual', 'new_error_group'));
ALTER TABLE event_webhooks DROP CONSTRAINT event_webhooks_events_check;
ALTER TABLE event_webhooks ADD CONSTRAINT event_webhooks_events_check
    CHECK (cardinality(events) BETWEEN 1 AND 3 AND events <@ ARRAY['goal', 'order', 'error_group']);
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test', 'goal', 'order', 'error_group'));

-- +goose Down
DELETE FROM notification_deliveries WHERE event = 'error_group';
ALTER TABLE notification_deliveries DROP CONSTRAINT notification_deliveries_event_check;
ALTER TABLE notification_deliveries ADD CONSTRAINT notification_deliveries_event_check
    CHECK (event IN ('fired', 'resolved', 'report', 'test', 'goal', 'order'));
DELETE FROM event_webhooks WHERE events = ARRAY['error_group'];
UPDATE event_webhooks SET events = array_remove(events, 'error_group');
ALTER TABLE event_webhooks DROP CONSTRAINT event_webhooks_events_check;
ALTER TABLE event_webhooks ADD CONSTRAINT event_webhooks_events_check
    CHECK (cardinality(events) BETWEEN 1 AND 2 AND events <@ ARRAY['goal', 'order']);
DELETE FROM alerts WHERE condition = 'new_error_group';
ALTER TABLE alerts DROP CONSTRAINT alerts_condition_check;
ALTER TABLE alerts ADD CONSTRAINT alerts_condition_check
    CHECK (condition IN ('above', 'below', 'change_pct_up', 'change_pct_down', 'tracking_stopped', 'unusual'));
UPDATE sites SET features = array_remove(features, 'errors'), modules = array_remove(modules, 'errors');
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_features_check;
ALTER TABLE sites ADD CONSTRAINT sites_features_check
    CHECK (features <@ '{ecommerce,funnels,behavior,performance,internal_search,content,insights,app,subscriptions}'::text[]);
ALTER TABLE sites DROP CONSTRAINT IF EXISTS sites_modules_check;
ALTER TABLE sites ADD CONSTRAINT sites_modules_check
    CHECK (modules <@ '{ecommerce,funnels,behavior,performance,search,content,insights,app,subscriptions}'::text[]);
DROP TABLE error_groups;
