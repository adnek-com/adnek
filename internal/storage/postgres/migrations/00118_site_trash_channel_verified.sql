-- +goose Up
-- Site trash (MCP concept §7 delete_site, §9): a deleted site keeps its row with deleted_at for 30 days, hidden from
-- every list, report and the collector (events are dropped with reason site_deleted), and can be restored by an owner
-- or admin; the worker's retention job then deletes it for good (the pending_site_deletions trigger purges its events).
-- Old pods do not filter the column: during a rollout they may still list a site deleted on a new pod.
ALTER TABLE sites ADD COLUMN deleted_at timestamptz;

-- The pre-org lookup by id (00044) skips deleted sites like the lists do.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_sites_by_ids(ids integer[]) RETURNS SETOF sites LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM sites WHERE id = ANY(ids) AND deleted_at IS NULL;
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN -- CREATE OR REPLACE resets these (00044): definer rights, pinned search_path
    EXECUTE format('ALTER FUNCTION adnek_sites_by_ids(integer[]) SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
END $$;
-- +goose StatementEnd

-- A notification channel is verified once a person sent a successful test to it from the web UI; changing its URL
-- clears it. MCP clients may only send to verified channels (concept §7, alerts and webhooks at T2).
ALTER TABLE notification_channels ADD COLUMN verified_at timestamptz;

-- +goose Down
ALTER TABLE notification_channels DROP COLUMN verified_at;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION adnek_sites_by_ids(ids integer[]) RETURNS SETOF sites LANGUAGE plpgsql AS $$
DECLARE prev text := COALESCE(current_setting('adnek.org_id', true), '');
BEGIN
    PERFORM set_config('adnek.org_id', '*', true);
    RETURN QUERY SELECT * FROM sites WHERE id = ANY(ids);
    PERFORM set_config('adnek.org_id', prev, true);
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN -- CREATE OR REPLACE resets these (00044): definer rights, pinned search_path
    EXECUTE format('ALTER FUNCTION adnek_sites_by_ids(integer[]) SECURITY DEFINER SET search_path = %I, pg_temp', current_schema());
END $$;
-- +goose StatementEnd
DELETE FROM sites WHERE deleted_at IS NOT NULL;
ALTER TABLE sites DROP COLUMN deleted_at;
