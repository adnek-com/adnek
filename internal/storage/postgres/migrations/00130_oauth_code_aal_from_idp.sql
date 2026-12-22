-- +goose Up
-- An authorization code consented to in an SSO session whose two-step verification came from the org's identity
-- provider carries that into its grant (oauth_grants.aal_from_idp), so the grant counts as two-step verification in
-- that org like the session did.
ALTER TABLE oauth_codes ADD COLUMN aal_from_idp boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE oauth_codes DROP COLUMN aal_from_idp;
