-- +goose Up
-- Conversion goals. Evaluated at query time on raw events (retroactive), so nothing else stores them.
CREATE TABLE goals (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id     integer NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    match_type  text NOT NULL CHECK (match_type IN ('path_equals', 'path_starts_with', 'path_contains', 'event_name')),
    match_value text NOT NULL CHECK (match_value <> '' AND char_length(match_value) <= 512),
    value       numeric(18, 4) CHECK (value >= 0),
    archived    boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (site_id, name)
);
CREATE INDEX goals_org_id_idx ON goals (org_id);

-- +goose Down
DROP TABLE goals;
