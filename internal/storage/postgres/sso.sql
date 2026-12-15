-- Single sign-on (migration 00030, internal/sso).

-- name: SSOConnection :one
SELECT * FROM sso_connections WHERE org_id = $1;

-- name: SSOConnectionByID :one
SELECT * FROM sso_connections WHERE id = $1;

-- name: UpsertSSOConnection :one
INSERT INTO sso_connections (org_id, issuer, client_id, secret_enc, allowed_domains, jit_enabled, default_role,
                             groups_claim, role_mapping, enabled, created_by, type, saml_metadata_url, saml_metadata,
                             saml_metadata_at, saml_email_attribute, saml_sign_requests, saml_sp_key_enc, saml_sp_cert,
                             mfa_trust, mfa_values, id_jag_enabled)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
ON CONFLICT (org_id) DO UPDATE SET issuer = EXCLUDED.issuer, client_id = EXCLUDED.client_id,
    secret_enc = EXCLUDED.secret_enc, allowed_domains = EXCLUDED.allowed_domains, jit_enabled = EXCLUDED.jit_enabled,
    default_role = EXCLUDED.default_role, groups_claim = EXCLUDED.groups_claim, role_mapping = EXCLUDED.role_mapping,
    enabled = EXCLUDED.enabled, type = EXCLUDED.type, saml_metadata_url = EXCLUDED.saml_metadata_url,
    saml_metadata = EXCLUDED.saml_metadata, saml_metadata_at = EXCLUDED.saml_metadata_at,
    saml_email_attribute = EXCLUDED.saml_email_attribute, saml_sign_requests = EXCLUDED.saml_sign_requests,
    saml_sp_key_enc = EXCLUDED.saml_sp_key_enc, saml_sp_cert = EXCLUDED.saml_sp_cert, mfa_trust = EXCLUDED.mfa_trust,
    mfa_values = EXCLUDED.mfa_values, id_jag_enabled = EXCLUDED.id_jag_enabled, updated_at = now()
RETURNING id;

-- UpdateSAMLMetadata stores refreshed IdP metadata (migration 00036).
-- name: UpdateSAMLMetadata :exec
UPDATE sso_connections SET saml_metadata = $2, saml_metadata_at = now() WHERE id = $1 AND type = 'saml';

-- ConsumeSAMLAssertion records an accepted assertion ID; 0 rows = already used (replay). Also purges old IDs.
-- name: ConsumeSAMLAssertion :execrows
WITH purge AS (DELETE FROM saml_assertions WHERE expires_at < now() - interval '1 hour')
INSERT INTO saml_assertions (connection_id, assertion_id, expires_at) VALUES ($1, $2, $3)
ON CONFLICT (connection_id, assertion_id) DO NOTHING;

-- name: SetSSOEnforced :exec
UPDATE org_policies SET sso_enforced = $2, updated_at = now(), updated_by = sqlc.narg(updated_by) WHERE org_id = $1;

-- name: SSOEnforced :one
SELECT sso_enforced FROM org_policies WHERE org_id = $1;

-- name: DeleteSSOConnection :execrows
DELETE FROM sso_connections WHERE org_id = $1;

-- name: VerifiedDomainOrg :one
-- Any org (adnek_verified_domain_org, 00044): which org holds the domain, whichever is asking.
SELECT org_id::integer FROM adnek_verified_domain_org(sqlc.arg(domain)::text) AS org_id WHERE org_id IS NOT NULL;

-- name: OrgDomains :many
SELECT domain, verification_token, verified_at, created_at FROM org_domains WHERE org_id = $1 ORDER BY domain;

-- name: AddOrgDomain :one
INSERT INTO org_domains (org_id, domain, verification_token) VALUES ($1, $2, $3)
RETURNING domain, verification_token, verified_at, created_at;

-- name: VerifyOrgDomain :execrows
UPDATE org_domains SET verified_at = now() WHERE org_id = $1 AND domain = $2 AND verified_at IS NULL;

-- name: DeleteOrgDomain :execrows
DELETE FROM org_domains WHERE org_id = $1 AND domain = $2;

-- name: IdentityUser :one
SELECT user_id FROM user_identities WHERE connection_id = $1 AND subject = $2;

-- name: LinkIdentity :exec
INSERT INTO user_identities (connection_id, subject, user_id, last_login_at) VALUES ($1, $2, $3, now())
ON CONFLICT (connection_id, subject) DO UPDATE SET last_login_at = now();

-- name: SetMembershipRole :exec
UPDATE memberships SET role = $3 WHERE org_id = $1 AND user_id = $2 AND role <> 'owner';

-- name: BreakGlassOwners :one
SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id
WHERE m.org_id = $1 AND m.role = 'owner' AND u.status = 'active'
  AND (u.password_hash IS NOT NULL OR EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id));

-- SSOUserPolicies: the orgs that require SSO from this user (email domain verified by the org, not an owner) with
-- the token re-auth window and the user's last SSO sign-in there. Every org of the user (pre-org functions, 00044).
-- name: SSOUserPolicies :many
SELECT p.org_id, p.sso_token_reauth_days,
       COALESCE((SELECT max(i.last_login_at) FROM user_identities i
        WHERE i.user_id = u.id AND adnek_sso_connection_org(i.connection_id) = p.org_id), 'epoch')::timestamptz AS last_login_at
FROM adnek_user_org_policies(sqlc.arg(user_id)) p
JOIN adnek_user_memberships(sqlc.arg(user_id)) m ON m.org_id = p.org_id AND m.role <> 'owner'
JOIN users u ON u.id = m.user_id
WHERE p.sso_enforced AND adnek_verified_domain_org(split_part(u.email, '@', 2)) = p.org_id;

-- name: AnySSOEnabled :one
SELECT adnek_any_sso_enabled()::boolean;

-- SSOConnectionOrg is the org of a connection, in any org, 0 if unknown (adnek_sso_connection_org, migration 00044).
-- name: SSOConnectionOrg :one
SELECT COALESCE(adnek_sso_connection_org(sqlc.arg(id)::bigint), 0)::integer AS org_id;

-- IDJAGConnections are the ids of the enabled OIDC connections of any org that accept ID-JAGs from an issuer
-- (adnek_id_jag_connections, migration 00119).
-- name: IDJAGConnections :one
SELECT adnek_id_jag_connections(sqlc.arg(issuer)::text)::bigint[] AS ids;
