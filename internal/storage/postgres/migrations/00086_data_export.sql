-- +goose Up
-- Raw data export (docs/data-export.md): one S3-compatible bucket per org, written daily by the worker's export job
-- with one events and one visits file per website or app and UTC day. The secret access key is sealed with
-- ADNEK_SECRET_KEY (iam.Sealer, re-sealed by `adnek secrets rotate`). export_runs is the per-day status shown in
-- Settings and the job's to-do list (a day is done once it succeeded). Old pods neither read nor write the tables.
CREATE TABLE export_destinations (
    org_id        integer PRIMARY KEY REFERENCES orgs (id) ON DELETE CASCADE,
    enabled       boolean NOT NULL DEFAULT true,
    endpoint      text NOT NULL CHECK (length(endpoint) <= 512),
    bucket        text NOT NULL CHECK (length(bucket) BETWEEN 3 AND 63),
    prefix        text NOT NULL DEFAULT '' CHECK (length(prefix) <= 512),
    region        text NOT NULL DEFAULT 'us-east-1' CHECK (length(region) <= 64),
    access_key_id text NOT NULL CHECK (length(access_key_id) <= 256),
    secret_sealed bytea NOT NULL,
    visitor_ids   boolean NOT NULL DEFAULT false,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE export_destinations ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON export_destinations USING (adnek_tenant_ok(org_id));

CREATE TABLE export_runs (
    org_id      integer NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
    site_id     integer NOT NULL REFERENCES sites (id) ON DELETE CASCADE,
    day         date NOT NULL,
    ok          boolean NOT NULL,
    attempts    integer NOT NULL DEFAULT 1,
    events      bigint NOT NULL DEFAULT 0,
    visits      bigint NOT NULL DEFAULT 0,
    error       text NOT NULL DEFAULT '' CHECK (length(error) <= 500),
    finished_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (site_id, day)
);
CREATE INDEX export_runs_org ON export_runs (org_id, finished_at DESC);
ALTER TABLE export_runs ENABLE ROW LEVEL SECURITY, FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON export_runs USING (adnek_tenant_ok(org_id));

-- +goose Down
DROP TABLE export_runs;
DROP TABLE export_destinations;
