-- +goose Up
-- Alerts, scheduled reports and their delivery outbox.

-- Slack / Microsoft Teams incoming webhooks and generic signed webhooks of an org. The URL embeds a token for
-- Slack and Teams, so it is sealed (iam.Sealer, ADNEK_SECRET_KEY) like the webhook signing secret; url_host is
-- the only part shown again.
CREATE TABLE notification_channels (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id             integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name               text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    kind               text NOT NULL CHECK (kind IN ('slack', 'teams', 'webhook')),
    url_host           text NOT NULL,
    url_sealed         bytea NOT NULL,
    secret_sealed      bytea,
    created_by_user_id bigint REFERENCES users ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);

-- Threshold alerts on one site. channels = {"member_ids": [...], "channel_ids": [...]}: org members get email,
-- channels get a post. last_period is the start of the last evaluated period (idempotency across restarts).
CREATE TABLE alerts (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id             integer NOT NULL,
    site_id            integer NOT NULL,
    name               text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    metric             text NOT NULL CHECK (metric <> ''),
    filter             text NOT NULL DEFAULT '' CHECK (char_length(filter) <= 4000),
    period             text NOT NULL CHECK (period IN ('hour', 'day', 'week')),
    condition          text NOT NULL CHECK (condition IN ('above', 'below', 'change_pct_up', 'change_pct_down')),
    threshold          double precision NOT NULL,
    channels           jsonb NOT NULL DEFAULT '{}',
    enabled            boolean NOT NULL DEFAULT true,
    last_state         text NOT NULL DEFAULT 'ok' CHECK (last_state IN ('ok', 'firing')),
    last_value         double precision,
    last_period        timestamptz,
    last_fired_at      timestamptz,
    created_by_user_id bigint REFERENCES users ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX alerts_org_site_idx ON alerts (org_id, site_id);

-- Scheduled email reports over one or more sites of an org. Recipients are org members (user ids, resolved and
-- access-checked at send time), never free-form addresses. ponytail: site_ids and member_ids are arrays without
-- foreign keys; deleted sites and users are skipped at send time. A join table if that ever needs cleaning.
CREATE TABLE scheduled_reports (
    id                 bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id             integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name               text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    site_ids           integer[] NOT NULL CHECK (cardinality(site_ids) BETWEEN 1 AND 20),
    sections           jsonb NOT NULL,
    period             text NOT NULL CHECK (period IN ('daily', 'weekly', 'monthly')),
    send_hour          smallint NOT NULL CHECK (send_hour BETWEEN 0 AND 23),
    timezone           text NOT NULL,
    csv                boolean NOT NULL DEFAULT false,
    member_ids         bigint[] NOT NULL CHECK (cardinality(member_ids) BETWEEN 1 AND 50),
    enabled            boolean NOT NULL DEFAULT true,
    last_period        timestamptz,
    last_sent_at       timestamptz,
    created_by_user_id bigint REFERENCES users ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX scheduled_reports_org_idx ON scheduled_reports (org_id);

-- Delivery log and outbox: one row per message and target. pending rows are retried with backoff by the
-- notifications job; the payload is dropped once the row is final.
CREATE TABLE notification_deliveries (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id          integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    alert_id        bigint REFERENCES alerts ON DELETE CASCADE,
    report_id       bigint REFERENCES scheduled_reports ON DELETE CASCADE,
    channel_id      bigint REFERENCES notification_channels ON DELETE SET NULL,
    event           text NOT NULL CHECK (event IN ('fired', 'resolved', 'report', 'test')),
    kind            text NOT NULL CHECK (kind IN ('email', 'slack', 'teams', 'webhook')),
    target          text NOT NULL,
    status          text NOT NULL CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        smallint NOT NULL DEFAULT 0,
    next_attempt_at timestamptz,
    error           text NOT NULL DEFAULT '',
    payload         bytea,
    created_at      timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz
);
CREATE INDEX notification_deliveries_pending_idx ON notification_deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX notification_deliveries_org_idx ON notification_deliveries (org_id, created_at DESC);
CREATE INDEX notification_deliveries_alert_idx ON notification_deliveries (alert_id, created_at DESC) WHERE alert_id IS NOT NULL;
CREATE INDEX notification_deliveries_report_idx ON notification_deliveries (report_id, created_at DESC) WHERE report_id IS NOT NULL;

-- +goose Down
DROP TABLE notification_deliveries;
DROP TABLE scheduled_reports;
DROP TABLE alerts;
DROP TABLE notification_channels;
