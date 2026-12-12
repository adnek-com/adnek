-- +goose Up
-- Per-site privacy and data retention. Columns (not one jsonb) so Postgres enforces the allowed values,
-- validates the IP ranges (cidr) and keeps the defaults in the schema; the application normalises first.
-- retention_ran_at: last day the worker's retention job finished for the site (at most one run per UTC day).
ALTER TABLE sites
    ADD COLUMN retention_months integer NOT NULL DEFAULT 25 CHECK (retention_months IN (0, 6, 13, 25, 37)),
    ADD COLUMN respect_dnt boolean NOT NULL DEFAULT true,
    ADD COLUMN store_ip_none boolean NOT NULL DEFAULT false,
    ADD COLUMN excluded_ips cidr[] NOT NULL DEFAULT '{}' CHECK (cardinality(excluded_ips) <= 100),
    ADD COLUMN excluded_user_agents text[] NOT NULL DEFAULT '{}' CHECK (cardinality(excluded_user_agents) <= 50),
    ADD COLUMN excluded_query_params text[] NOT NULL DEFAULT '{}' CHECK (cardinality(excluded_query_params) <= 50),
    ADD COLUMN retention_ran_at timestamptz;

-- +goose Down
ALTER TABLE sites
    DROP COLUMN retention_months,
    DROP COLUMN respect_dnt,
    DROP COLUMN store_ip_none,
    DROP COLUMN excluded_ips,
    DROP COLUMN excluded_user_agents,
    DROP COLUMN excluded_query_params,
    DROP COLUMN retention_ran_at;
