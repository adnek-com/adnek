-- +goose Up
-- Two more alert conditions (internal/notify): tracking_stopped (no event for threshold hours) and unusual (the value
-- leaves the range expected from the same weekday of the last baseline_weeks weeks; threshold is the sensitivity k).
-- Old pods ignore the new columns (their queries list columns explicitly).
ALTER TABLE alerts DROP CONSTRAINT alerts_condition_check;
ALTER TABLE alerts ADD CONSTRAINT alerts_condition_check
    CHECK (condition IN ('above', 'below', 'change_pct_up', 'change_pct_down', 'tracking_stopped', 'unusual'));
ALTER TABLE alerts
    ADD COLUMN baseline_weeks smallint NOT NULL DEFAULT 0 CHECK (baseline_weeks = 0 OR baseline_weeks BETWEEN 4 AND 8),
    ADD COLUMN min_change double precision NOT NULL DEFAULT 0 CHECK (min_change >= 0);

-- +goose Down
DELETE FROM alerts WHERE condition IN ('tracking_stopped', 'unusual');
ALTER TABLE alerts DROP COLUMN baseline_weeks, DROP COLUMN min_change;
ALTER TABLE alerts DROP CONSTRAINT alerts_condition_check;
ALTER TABLE alerts ADD CONSTRAINT alerts_condition_check
    CHECK (condition IN ('above', 'below', 'change_pct_up', 'change_pct_down'));
