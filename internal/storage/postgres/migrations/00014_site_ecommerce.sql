-- +goose Up
-- Per-site switch for the Ecommerce reports. Tracking works either way.
ALTER TABLE sites ADD COLUMN ecommerce_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE sites DROP COLUMN ecommerce_enabled;
