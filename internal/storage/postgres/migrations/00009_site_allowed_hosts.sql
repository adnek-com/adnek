-- +goose Up
-- Per-site extra hosts whose pages may send events (the site domain and its subdomains always may).
ALTER TABLE sites
    ADD COLUMN allowed_hosts text[] NOT NULL DEFAULT '{}' CHECK (cardinality(allowed_hosts) <= 50);

-- +goose Down
ALTER TABLE sites DROP COLUMN allowed_hosts;
