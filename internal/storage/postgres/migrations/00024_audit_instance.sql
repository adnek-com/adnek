-- +goose Up
-- Instance-wide audit view: newest-first pages across every org without a full partition scan.
-- Org pages keep using audit_events_org_time_idx. Created on the partitioned parent, so every partition (and every
-- partition audit_ensure_partitions creates later) gets it.
CREATE INDEX audit_events_time_idx ON audit_events (occurred_at DESC, id DESC);

-- +goose Down
DROP INDEX audit_events_time_idx;
