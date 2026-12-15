-- +goose Up
-- Embed profiles (MCP concept §6.6, use case 1b): what the embed tokens (adke_) an app's backend mints for its end
-- users may do on /mcp/embed. The tokens are signed, not stored; each use reads its profile, so enabled = false stops
-- all of them at once. filter_dimension is a trusted dimension (props.srv_* or visit_props.srv_*, custom properties
-- only an ingest token can send) and classes never include visitor or error_text. Old pods neither read nor write it.
CREATE TABLE embed_profiles (
    id               bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id           integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name             text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    site_ids         integer[] NOT NULL CHECK (cardinality(site_ids) BETWEEN 1 AND 100),
    filter_dimension text NOT NULL CHECK (filter_dimension ~ '^(props|visit_props)\.srv_[A-Za-z0-9_.-]{1,60}$'),
    tools            text[] NOT NULL CHECK (cardinality(tools) >= 1 AND tools <@ ARRAY['query', 'get_timeseries', 'get_anomalies']),
    classes          text[] NOT NULL CHECK ('aggregate' = ANY (classes) AND classes <@ ARRAY['aggregate', 'commerce']),
    ttl_minutes      integer NOT NULL CHECK (ttl_minutes BETWEEN 1 AND 60),
    quota_per_min    integer NOT NULL CHECK (quota_per_min BETWEEN 1 AND 600),
    enabled          boolean NOT NULL DEFAULT true,
    created_by       bigint REFERENCES users ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX embed_profiles_org ON embed_profiles (org_id);
ALTER TABLE embed_profiles ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON embed_profiles USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE embed_profiles;
