-- +goose Up
-- Site groups: sites of one org that share visitor identity, opt-in per group. Each
-- mechanism is a switch; the controller confirmation (same data controller under GDPR) is required and recorded.
CREATE TABLE site_groups (
    id                      integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id                  integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name                    text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100),
    share_cookieless        boolean NOT NULL DEFAULT true,
    share_consented         boolean NOT NULL DEFAULT true,
    share_user_ids          boolean NOT NULL DEFAULT true,
    controller_confirmed_at timestamptz NOT NULL,
    controller_confirmed_by bigint REFERENCES users (id) ON DELETE SET NULL,
    created_at              timestamptz NOT NULL DEFAULT now(),
    UNIQUE (org_id, id)
);
CREATE UNIQUE INDEX site_groups_org_name_key ON site_groups (org_id, lower(name));

-- A site is in at most one group (primary key). Deleting a site or a group removes the member row.
CREATE TABLE site_group_members (
    site_id  integer PRIMARY KEY,
    org_id   integer NOT NULL,
    group_id integer NOT NULL,
    FOREIGN KEY (org_id, group_id) REFERENCES site_groups (org_id, id) ON DELETE CASCADE,
    FOREIGN KEY (org_id, site_id) REFERENCES sites (org_id, id) ON DELETE CASCADE
);
CREATE INDEX site_group_members_group_idx ON site_group_members (group_id);

-- +goose Down
DROP TABLE site_group_members;
DROP TABLE site_groups;
