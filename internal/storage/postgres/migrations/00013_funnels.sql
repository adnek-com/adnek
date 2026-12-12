-- +goose Up
-- Funnels: ordered steps evaluated at query time on raw events (retroactive), so nothing
-- else stores them. steps = [{type, value, label?}], 2-10 entries, validated by sites.FunnelDefinition.
CREATE TABLE funnels (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id         integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id        integer NOT NULL,
    name           text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    steps          jsonb NOT NULL CHECK (jsonb_typeof(steps) = 'array' AND jsonb_array_length(steps) BETWEEN 2 AND 10),
    window_seconds integer NOT NULL DEFAULT 0 CHECK (window_seconds BETWEEN 0 AND 604800),
    mode           text NOT NULL DEFAULT 'same_visit' CHECK (mode IN ('same_visit', 'across_visits')),
    strict_order   boolean NOT NULL DEFAULT false,
    archived       boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (site_id, name),
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX funnels_org_site_idx ON funnels (org_id, site_id);

-- +goose Down
DROP TABLE funnels;
