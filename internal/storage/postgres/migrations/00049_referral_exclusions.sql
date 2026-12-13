-- +goose Up
-- Per-site referral exclusions: hosts (with their subdomains) that never count as a referrer, e.g. payment providers
-- and single sign-on pages. Old pods neither read nor write the column.
ALTER TABLE sites
    ADD COLUMN referral_exclusions text[] NOT NULL DEFAULT '{}' CHECK (cardinality(referral_exclusions) <= 50);

-- +goose Down
ALTER TABLE sites DROP COLUMN referral_exclusions;
