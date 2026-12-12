-- +goose Up
-- Scheduled reports can attach a PDF.
ALTER TABLE scheduled_reports ADD COLUMN pdf boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE scheduled_reports DROP COLUMN pdf;
