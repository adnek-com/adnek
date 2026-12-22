-- +goose Up
-- Audit events are append-only for request work (IAM-7): the role adnek_app, which serves every request (migration
-- 00042), can insert and read them but neither change nor delete one, also not through a partition. System work (the
-- login role: IP truncation after 30 days, dropping old partitions) is unaffected. Without the role (no CREATEROLE at
-- install) requests run as the login role and this guard does not apply.
-- +goose StatementBegin
CREATE FUNCTION adnek_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_user = 'adnek_app' THEN
        RAISE EXCEPTION 'audit events are append-only' USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN COALESCE(NEW, OLD);
END $$;
-- +goose StatementEnd
CREATE TRIGGER audit_append_only BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION adnek_audit_append_only();

-- +goose Down
DROP TRIGGER audit_append_only ON audit_events;
DROP FUNCTION adnek_audit_append_only();
