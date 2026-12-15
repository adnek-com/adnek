-- +goose NO TRANSACTION
-- +goose Up
-- One row of no organization (org_id 4294967295) that tells adnek at start whether its read user's row policies are
-- in place (clickhouse.DB.RowPolicies, docs/configuration.md "Row policies"): the policies hide it unless a query
-- names that organization in the custom setting SQL_adnek_org.
CREATE TABLE IF NOT EXISTS row_policy_probe (org_id UInt32, site_id UInt32) ENGINE = MergeTree ORDER BY org_id;
INSERT INTO row_policy_probe SELECT 4294967295, 0 WHERE (SELECT count() FROM row_policy_probe) = 0;

-- +goose Down
DROP TABLE IF EXISTS row_policy_probe;
