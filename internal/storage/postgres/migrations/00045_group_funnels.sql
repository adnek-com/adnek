-- +goose Up
-- Saved cross-site funnels of a site group: ordered steps on the group's member sites, evaluated at query time on
-- raw events (people joined by visitor id across the members), so nothing else stores them.
-- steps = [{site_id, path?, goal_id?, label?}], 2-10 entries, validated by semantic.CheckGroupFunnel. Deleting the
-- group deletes its funnels.
CREATE TABLE group_funnels (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id      integer NOT NULL,
    group_id    integer NOT NULL,
    name        text NOT NULL CHECK (name <> '' AND char_length(name) <= 100),
    steps       jsonb NOT NULL CHECK (jsonb_typeof(steps) = 'array' AND jsonb_array_length(steps) BETWEEN 2 AND 10),
    window_days smallint NOT NULL DEFAULT 7 CHECK (window_days BETWEEN 1 AND 30),
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (group_id, name),
    FOREIGN KEY (org_id, group_id) REFERENCES site_groups (org_id, id) ON DELETE CASCADE
);

-- A tenant table (00042, fail-closed since 00044): rows of other orgs are invisible and cannot be written.
ALTER TABLE group_funnels ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON group_funnels USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE group_funnels;
