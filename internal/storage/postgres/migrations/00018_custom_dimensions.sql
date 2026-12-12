-- +goose Up
-- Custom dimensions: names for custom props per site. The values are the props the
-- tracker already stores on every event (no schema change at runtime); a dimension only says how to read a prop:
-- per action (props.<key>) or per visit (visit_props.<key>, the visit's first non-empty value).
CREATE TABLE custom_dimensions (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id     integer NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    name        text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    key         text NOT NULL CHECK (key ~ '^[A-Za-z0-9_.-]{1,64}$'),
    scope       text NOT NULL CHECK (scope IN ('visit', 'action')),
    description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
    active      boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (site_id, key),
    UNIQUE (site_id, name)
);
CREATE INDEX custom_dimensions_org_id_idx ON custom_dimensions (org_id);

-- +goose Down
DROP TABLE custom_dimensions;
