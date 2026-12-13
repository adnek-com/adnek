-- +goose Up
-- Custom channel rules per org: one ordered list [{name, conditions: [{field, op, value}]}], first match wins,
-- validated by sites.ValidateChannelRules and applied at query time as the dimension custom_channel (so they cover
-- the whole history). Old pods neither read nor write the table.
CREATE TABLE channel_rules (
    org_id     integer PRIMARY KEY REFERENCES orgs (id) ON DELETE CASCADE,
    rules      jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(rules) = 'array' AND jsonb_array_length(rules) <= 50),
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE channel_rules ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON channel_rules USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE channel_rules;
