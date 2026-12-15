-- +goose Up
-- Embed profiles may allow render_chart (MCP concept §11 P4): it runs its query through Engine.Run like query, so the
-- token's row filter applies (iam.EmbedTools). Old pods do not offer the tool and refuse it in new profiles.
ALTER TABLE embed_profiles DROP CONSTRAINT embed_profiles_tools_check;
ALTER TABLE embed_profiles ADD CONSTRAINT embed_profiles_tools_check
    CHECK (cardinality(tools) >= 1 AND tools <@ ARRAY['query', 'get_timeseries', 'get_anomalies', 'render_chart']);

-- +goose Down
UPDATE embed_profiles SET tools = array_remove(tools, 'render_chart');
UPDATE embed_profiles SET tools = ARRAY['query'] WHERE cardinality(tools) = 0;
ALTER TABLE embed_profiles DROP CONSTRAINT embed_profiles_tools_check;
ALTER TABLE embed_profiles ADD CONSTRAINT embed_profiles_tools_check
    CHECK (cardinality(tools) >= 1 AND tools <@ ARRAY['query', 'get_timeseries', 'get_anomalies']);
