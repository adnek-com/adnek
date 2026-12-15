-- +goose Up
-- An identity assertion grant (ID-JAG) whose identity provider vouched for two-step verification under the SSO
-- connection's trust setting counts as two-step verification in its org, as an SSO session's aal_from_idp does.
ALTER TABLE oauth_grants ADD COLUMN aal_from_idp boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE oauth_grants DROP COLUMN aal_from_idp;
