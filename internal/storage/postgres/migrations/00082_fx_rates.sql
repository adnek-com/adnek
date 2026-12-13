-- +goose Up
-- ECB euro foreign exchange reference rates (units of the currency per 1 EUR) by day, downloaded daily by the worker
-- (internal/fx). Reference data for every org, no tenant column and no row-level security (like daily_salts). The
-- embedded copy of the last 90 days covers an empty table. Old pods neither read nor write it.
CREATE TABLE fx_rates (
    day      date NOT NULL,
    currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    rate     double precision NOT NULL CHECK (rate > 0),
    PRIMARY KEY (day, currency)
);

-- +goose Down
DROP TABLE fx_rates;
