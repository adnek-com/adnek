-- +goose Up
-- Tracking options per site: the query parameters that mark a pageview as a site search,
-- and two privacy switches (both off by default; compliance presets keep them off): cross-domain linking of consented
-- visitor ids and pseudonymised user ids (adnek('setUserId')). Both apply only to events sent with consent.
ALTER TABLE sites
    ADD COLUMN search_params text[] NOT NULL DEFAULT '{q,query,s,search,keyword}' CHECK (cardinality(search_params) <= 20),
    ADD COLUMN cross_domain_linking boolean NOT NULL DEFAULT false,
    ADD COLUMN user_id_enabled boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE sites
    DROP COLUMN search_params,
    DROP COLUMN cross_domain_linking,
    DROP COLUMN user_id_enabled;
