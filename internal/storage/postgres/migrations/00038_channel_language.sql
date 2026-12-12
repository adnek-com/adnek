-- +goose Up
-- Language of a notification channel's messages (Slack, Teams, webhook text).
-- Members get alert and report emails in their own users.locale; a channel has no user, so it carries its own.
ALTER TABLE notification_channels ADD COLUMN language text NOT NULL DEFAULT 'en' CHECK (language IN ('en', 'de'));

-- +goose Down
ALTER TABLE notification_channels DROP COLUMN language;
