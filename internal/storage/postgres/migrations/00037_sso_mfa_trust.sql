-- +goose Up
-- "Trust the IdP for MFA" per SSO connection:
--   evidence  (default) a sign-in counts as two-step only when the IdP says so (OIDC amr/acr, SAML AuthnContextClassRef)
--   trust     the IdP enforces two-step verification: every sign-in through the connection counts as two-step
--   require   like evidence, and a sign-in without that evidence is rejected
-- mfa_values are extra acr / AuthnContextClassRef values that count as evidence. sessions.idp_mfa records the
-- evidence a session was signed in with ('' = none), e.g. 'amr:mfa' or 'authn_context:<class>'.

ALTER TABLE sso_connections
    ADD COLUMN mfa_trust  text   NOT NULL DEFAULT 'evidence' CHECK (mfa_trust IN ('evidence', 'trust', 'require')),
    ADD COLUMN mfa_values text[] NOT NULL DEFAULT '{}';

ALTER TABLE sessions ADD COLUMN idp_mfa text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE sessions DROP COLUMN idp_mfa;
ALTER TABLE sso_connections DROP COLUMN mfa_trust, DROP COLUMN mfa_values;
