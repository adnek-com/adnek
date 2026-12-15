-- +goose Up
-- Per-site URL rewrite rules (sites.URLRule: pattern and replacement, applied in order by the collector before
-- storage). Old pods neither read nor write the column.
ALTER TABLE sites
    ADD COLUMN url_rules jsonb NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(url_rules) = 'array' AND jsonb_array_length(url_rules) <= 20);

-- +goose Down
ALTER TABLE sites DROP COLUMN url_rules;
