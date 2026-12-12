-- +goose Up
CREATE TABLE orgs (
    id         integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text NOT NULL CHECK (name <> ''),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sites (
    id         integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id     integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (name <> ''),
    domain     text NOT NULL CHECK (domain <> ''),
    timezone   text NOT NULL DEFAULT 'UTC',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sites_org_id_idx ON sites (org_id);

CREATE TABLE api_tokens (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    org_id       integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (name <> ''),
    token_hash   text NOT NULL UNIQUE,
    scopes       text[] NOT NULL DEFAULT '{}',
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    expires_at   timestamptz
);
CREATE INDEX api_tokens_org_id_idx ON api_tokens (org_id);

-- Global (not per org): the salt only pseudonymises visitor ids and is rotated daily.
CREATE TABLE daily_salts (
    day  date PRIMARY KEY,
    salt bytea NOT NULL CHECK (length(salt) = 32)
);

-- +goose Down
DROP TABLE daily_salts;
DROP TABLE api_tokens;
DROP TABLE sites;
DROP TABLE orgs;
