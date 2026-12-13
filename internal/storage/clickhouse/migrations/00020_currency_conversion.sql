-- +goose NO TRANSACTION
-- +goose Up
-- Amounts in another currency than the site's (orders, refunds, subscription events): the revenue columns hold the
-- converted amount in the site currency (currency), these the amount as sent, its currency and the ECB rate used
-- (revenue = original_revenue × fx_rate, rounded to 4 decimals; fx_rate 0 = no rate was found). Rows in the site
-- currency, and every row written before, read '' and 0.
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS original_currency LowCardinality(String) DEFAULT '',
    ADD COLUMN IF NOT EXISTS original_revenue Decimal(18, 4) DEFAULT 0,
    ADD COLUMN IF NOT EXISTS fx_rate Float64 DEFAULT 0;

-- +goose Down
ALTER TABLE events DROP COLUMN IF EXISTS original_currency, DROP COLUMN IF EXISTS original_revenue,
    DROP COLUMN IF EXISTS fx_rate;
