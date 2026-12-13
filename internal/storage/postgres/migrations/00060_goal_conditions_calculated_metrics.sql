-- +goose Up
-- Goal property conditions, the event value mode and path patterns (still evaluated at query time, so they apply to
-- the whole history), and calculated metrics per org. Old pods ignore the new goal columns (they count such goals
-- without their conditions until they are replaced) and match no path_matches goal.
-- conditions = [{key, op, value}], 0-5 entries, validated by sites.Goal.
ALTER TABLE goals ADD COLUMN conditions jsonb NOT NULL DEFAULT '[]'
    CHECK (jsonb_typeof(conditions) = 'array' AND jsonb_array_length(conditions) <= 5);
ALTER TABLE goals ADD COLUMN value_mode text NOT NULL DEFAULT 'fixed' CHECK (value_mode IN ('fixed', 'event'));
ALTER TABLE goals DROP CONSTRAINT goals_match_type_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_type_check CHECK (match_type IN ('path_equals', 'path_starts_with',
    'path_contains', 'path_matches', 'event_name', 'visit_duration', 'pages_per_visit', 'manual'));

-- Calculated metrics: ratio or difference of two catalog metrics, queried as calc:<id>; resolved per query.
CREATE TABLE calculated_metrics (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id     integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    op         text NOT NULL CHECK (op IN ('ratio', 'difference')),
    metric_a   text NOT NULL CHECK (metric_a <> '' AND char_length(metric_a) <= 200),
    metric_b   text NOT NULL CHECK (metric_b <> '' AND char_length(metric_b) <= 200),
    format     text NOT NULL CHECK (format IN ('number', 'percent', 'currency')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, name)
);
ALTER TABLE calculated_metrics ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON calculated_metrics USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE calculated_metrics;
DELETE FROM goals WHERE match_type = 'path_matches';
ALTER TABLE goals DROP CONSTRAINT goals_match_type_check;
ALTER TABLE goals ADD CONSTRAINT goals_match_type_check CHECK (match_type IN ('path_equals', 'path_starts_with',
    'path_contains', 'event_name', 'visit_duration', 'pages_per_visit', 'manual'));
ALTER TABLE goals DROP COLUMN value_mode;
ALTER TABLE goals DROP COLUMN conditions;
