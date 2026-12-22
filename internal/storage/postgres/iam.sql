-- IAM queries. Users, sessions and passkeys are global; everything else is scoped by org_id.

-- name: CreateUser :one
INSERT INTO users (email, email_verified_at, name, password_hash, status, locale)
VALUES (sqlc.arg(email), sqlc.narg(email_verified_at), sqlc.arg(name), sqlc.narg(password_hash), sqlc.arg(status), sqlc.arg(locale))
RETURNING id, created_at;

-- name: UserByEmail :one
SELECT u.id, u.email, u.email_verified_at, u.name, COALESCE(u.password_hash, '')::text AS password_hash, u.totp_secret_enc,
       EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id) AS has_passkey,
       u.is_instance_admin, u.status, u.locale, u.created_at, u.last_login_at
FROM users u WHERE u.email = $1;

-- name: UserByID :one
SELECT u.id, u.email, u.email_verified_at, u.name, COALESCE(u.password_hash, '')::text AS password_hash, u.totp_secret_enc,
       EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id) AS has_passkey,
       u.is_instance_admin, u.status, u.locale, u.created_at, u.last_login_at
FROM users u WHERE u.id = $1;

-- name: SetPasswordHash :execrows
UPDATE users SET password_hash = $2 WHERE id = $1;

-- name: MarkEmailVerified :execrows
UPDATE users SET email_verified_at = COALESCE(email_verified_at, now()) WHERE id = $1;

-- name: SetTOTP :execrows
UPDATE users SET totp_secret_enc = sqlc.narg(secret), totp_last_step = sqlc.narg(step) WHERE id = sqlc.arg(id);

-- ConsumeTOTPStep accepts a step only once and only moving forward (replay protection, also across pods).
-- name: ConsumeTOTPStep :execrows
UPDATE users SET totp_last_step = sqlc.arg(step)
WHERE id = sqlc.arg(id) AND (totp_last_step IS NULL OR totp_last_step < sqlc.arg(step));

-- name: DeleteRecoveryCodes :exec
DELETE FROM recovery_codes WHERE user_id = $1;

-- name: InsertRecoveryCode :exec
INSERT INTO recovery_codes (user_id, code_hash) VALUES ($1, $2);

-- name: UseRecoveryCode :execrows
UPDATE recovery_codes SET used_at = now() WHERE user_id = $1 AND code_hash = $2 AND used_at IS NULL;

-- name: AddPasskey :one
INSERT INTO webauthn_credentials (user_id, credential_id, public_key, sign_count, aaguid, transports,
    backup_eligible, backup_state, uv_initialized, name)
VALUES ($1, $2, $3, $4, sqlc.narg(aaguid), $5, $6, $7, $8, $9)
RETURNING id, created_at;

-- name: ListPasskeys :many
SELECT id, user_id, credential_id, public_key, sign_count, COALESCE(aaguid::text, '')::text AS aaguid, transports,
       backup_eligible, backup_state, uv_initialized, name, created_at, last_used_at
FROM webauthn_credentials WHERE user_id = $1 ORDER BY id;

-- name: UpdatePasskeyUse :execrows
UPDATE webauthn_credentials SET sign_count = $2, backup_state = $3, uv_initialized = $4, last_used_at = now()
WHERE credential_id = $1;

-- CreateSession also records the login on the user.
-- name: CreateSession :one
WITH s AS (
    INSERT INTO sessions (token_hash, user_id, auth_method, aal, auth_time, expires_at, ip_prefix, user_agent, sso_connection_id, idp_mfa,
                          aal_from_idp)
    VALUES (sqlc.arg(token_hash), sqlc.arg(user_id), sqlc.arg(auth_method), sqlc.arg(aal), sqlc.arg(auth_time),
            sqlc.arg(expires_at), CAST(sqlc.narg(ip_prefix)::text AS inet), sqlc.arg(user_agent), sqlc.narg(sso_connection_id),
            sqlc.arg(idp_mfa), sqlc.arg(aal_from_idp))
    RETURNING id, created_at, last_seen_at
), u AS (
    UPDATE users SET last_login_at = now() WHERE id = sqlc.arg(user_id)
)
SELECT id, created_at, last_seen_at FROM s;

-- name: SessionByHash :one
SELECT id, token_hash, user_id, auth_method, aal, auth_time, created_at, last_seen_at, expires_at,
       COALESCE(ip_prefix::text, '')::text AS ip_prefix, user_agent, revoked_at,
       COALESCE(sso_connection_id, 0)::bigint AS sso_connection_id,
       COALESCE(adnek_sso_connection_org(sessions.sso_connection_id), 0)::integer AS sso_org_id,
       idp_mfa, aal_from_idp
FROM sessions WHERE token_hash = $1;

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = now() WHERE id = $1 AND last_seen_at < now() - interval '1 minute';

-- name: TouchSessionOrg :exec
INSERT INTO session_org_activity (session_id, org_id) VALUES ($1, $2)
ON CONFLICT (session_id, org_id) DO UPDATE SET last_seen_at = now()
WHERE session_org_activity.last_seen_at < now() - interval '1 minute';

-- name: SessionOrgActivity :many
SELECT org_id, last_seen_at FROM adnek_session_org_activity($1); -- every org of the session (migration 00046)

-- name: RevokeSession :exec
UPDATE sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: RevokeUserSessions :exec
UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND id <> sqlc.arg(except_id) AND revoked_at IS NULL;

-- CreateLoginAttempt also purges expired attempts (they are useless after 5 minutes).
-- name: CreateLoginAttempt :exec
WITH purge AS (DELETE FROM login_attempts WHERE expires_at < now())
INSERT INTO login_attempts (token_hash, user_id, expires_at) VALUES ($1, $2, $3);

-- name: LoginAttemptByHash :one
SELECT user_id, failures, expires_at FROM login_attempts WHERE token_hash = $1 AND expires_at > now();

-- TryLoginAttempt counts one second-factor try of an unexpired attempt with fewer than max_tries (failures counts
-- every try): atomic, so parallel requests never get more tries than allowed. No row = gone, expired or used up.
-- name: TryLoginAttempt :one
UPDATE login_attempts SET failures = failures + 1
WHERE token_hash = $1 AND expires_at > now() AND failures < sqlc.arg(max_tries)::int
RETURNING user_id, failures;

-- DeleteLoginAttempt reports whether it deleted the attempt: only one request completes it.
-- name: DeleteLoginAttempt :execrows
DELETE FROM login_attempts WHERE token_hash = $1;

-- name: OrgPolicy :one
SELECT org_id, mfa_required, session_idle_minutes, session_max_hours, token_max_days, allow_non_expiring_tokens, mcp_enabled,
       mcp_scope_ceiling, mcp_deny_classes
FROM org_policies WHERE org_id = $1;

-- name: UserOrgPolicies :many
SELECT p.org_id, p.mfa_required, p.session_idle_minutes, p.session_max_hours, p.token_max_days,
       p.allow_non_expiring_tokens, p.mcp_enabled, p.mcp_scope_ceiling, p.mcp_deny_classes
FROM adnek_user_org_policies($1) p;

-- name: AddMembership :exec
INSERT INTO memberships (org_id, user_id, role, visitor_data, created_by) VALUES ($1, $2, $3, $4, sqlc.narg(created_by));

-- name: Membership :one
SELECT role, visitor_data FROM memberships WHERE org_id = $1 AND user_id = $2;

-- name: UserMemberships :many
SELECT org_id, role, visitor_data FROM adnek_user_memberships($1); -- every org of the user (migration 00044)

-- name: UserSiteGrants :many
SELECT org_id, site_id, role, visitor_data FROM adnek_user_site_grants($1);

-- name: ServiceAccountSiteGrants :many
SELECT org_id, site_id, role, visitor_data FROM site_grants WHERE service_account_id = $1;

-- name: InsertSiteGrant :exec
INSERT INTO site_grants (org_id, site_id, user_id, service_account_id, role, visitor_data, created_by)
VALUES ($1, $2, sqlc.narg(user_id), sqlc.narg(service_account_id), $3, $4, sqlc.narg(created_by));

-- name: CreateInvitation :one
INSERT INTO invitations (org_id, email, role, visitor_data, site_grants, delivery, token_hash, invited_by, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.narg(invited_by), $8)
RETURNING id, created_at;

-- name: InvitationByHash :one
SELECT id, org_id, email, role, visitor_data, site_grants, delivery, token_hash, COALESCE(invited_by, 0)::bigint AS invited_by,
       created_at, expires_at, accepted_at, revoked_at
FROM adnek_invitation_by_hash($1); -- any org: the token is the credential (migration 00044)

-- name: MarkInvitationAccepted :execrows
UPDATE invitations SET accepted_at = now(), accepted_by = sqlc.arg(user_id)
WHERE id = sqlc.arg(id) AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now();

-- name: RevokeInvitation :execrows
UPDATE invitations SET revoked_at = now() WHERE org_id = $1 AND id = $2 AND accepted_at IS NULL AND revoked_at IS NULL;

-- RenewInvitation replaces an open invitation's token (the old link stops working) and expiry; the resender
-- becomes the inviter.
-- name: RenewInvitation :execrows
UPDATE invitations SET token_hash = sqlc.arg(token_hash), expires_at = sqlc.arg(expires_at), delivery = sqlc.arg(delivery),
    invited_by = sqlc.narg(invited_by)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: CreateServiceAccount :one
INSERT INTO service_accounts (org_id, name, description, kind, role, visitor_data, expires_at, created_by, agent_group,
    supervisor_user_id, allowed_cidrs)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.narg(expires_at), sqlc.narg(created_by), sqlc.arg(agent_group),
    sqlc.narg(supervisor_user_id), sqlc.narg(allowed_cidrs)::cidr[])
RETURNING id, created_at;

-- The org's service account of approved ingest tokens (00120): one per org, created under a per-org advisory lock.
-- name: LockIngestServiceAccount :exec
SELECT pg_advisory_xact_lock(hashtext('adnek.ingest_service_account'), sqlc.arg(org_id)::int);

-- name: IngestServiceAccountID :one
SELECT id FROM service_accounts WHERE org_id = $1 AND ingest_tokens;

-- CreateIngestServiceAccount takes name, or name (MCP) when a person's account already has it.
-- name: CreateIngestServiceAccount :one
INSERT INTO service_accounts (org_id, name, description, kind, role, created_by, ingest_tokens)
VALUES (sqlc.arg(org_id), CASE WHEN EXISTS (SELECT 1 FROM service_accounts x WHERE x.org_id = sqlc.arg(org_id) AND x.name = sqlc.arg(name)::text)
    THEN sqlc.arg(name)::text || ' (MCP)' ELSE sqlc.arg(name)::text END, sqlc.arg(description), 'integration', sqlc.arg(role),
    sqlc.narg(created_by), true)
RETURNING id;

-- name: UpsertServiceAccountSiteGrant :exec
INSERT INTO site_grants (org_id, site_id, service_account_id, role, created_by)
VALUES (sqlc.arg(org_id), sqlc.arg(site_id), sqlc.arg(service_account_id), sqlc.arg(role), sqlc.narg(created_by))
ON CONFLICT (site_id, service_account_id) WHERE service_account_id IS NOT NULL DO UPDATE SET role = EXCLUDED.role;

-- name: ServiceAccountByID :one
SELECT id, org_id, name, description, kind, role, visitor_data, expires_at, disabled_at,
       COALESCE(created_by, 0)::bigint AS created_by, created_at, agent_group,
       COALESCE(supervisor_user_id, 0)::bigint AS supervisor_user_id, allowed_cidrs::text[] AS allowed_cidrs,
       write_without_confirmation
FROM service_accounts WHERE org_id = $1 AND id = $2;

-- name: CreateToken :one
INSERT INTO api_tokens (org_id, name, token_hash, scopes, kind, user_id, service_account_id, scopes_v2, site_ids,
    last4, created_by, expires_at, restrictions, oauth_client_id, client_jwks)
VALUES ($1, $2, $3, '{}', $4, sqlc.narg(user_id), sqlc.narg(service_account_id), $5, sqlc.narg(site_ids),
    $6, sqlc.narg(created_by), sqlc.narg(expires_at), sqlc.arg(restrictions), sqlc.narg(oauth_client_id), sqlc.narg(client_jwks))
RETURNING id, created_at;

-- TokenOrg is the org of a token in any org, 0 if unknown (adnek_token_org, migration 00044); TokenByHash then
-- reads it scoped to that org.
-- name: TokenOrg :one
SELECT COALESCE(adnek_token_org(sqlc.arg(token_hash)::text), 0)::integer AS org_id;

-- TokenByHash returns a token in any state with its owner's state and bumps last_used_at at most once per minute.
-- For an agent (MCP concept §5) it brings its group and its supervisor's membership in the token's org and account
-- status, so VerifyToken checks the supervision without further queries.
-- name: TokenByHash :one
WITH t AS (
    SELECT a.* FROM api_tokens a WHERE a.token_hash = sqlc.arg(token_hash)
), touched AS (
    UPDATE api_tokens SET last_used_at = now()
    WHERE id IN (SELECT t.id FROM t WHERE t.revoked_at IS NULL AND (t.last_used_at IS NULL OR t.last_used_at < now() - interval '1 minute'))
)
SELECT t.id, t.org_id, t.name, t.kind, COALESCE(t.user_id, 0)::bigint AS user_id,
       COALESCE(t.service_account_id, 0)::bigint AS service_account_id, t.token_hash, t.scopes, t.scopes_v2, t.site_ids,
       t.last4, COALESCE(t.created_by, 0)::bigint AS created_by, t.created_at, t.last_used_at, t.expires_at, t.revoked_at, t.restrictions,
       COALESCE(t.oauth_client_id, '')::text AS oauth_client_id, t.client_jwks,
       (CASE
           WHEN t.user_id IS NOT NULL THEN u.status = 'active'
           WHEN t.service_account_id IS NOT NULL THEN sa.disabled_at IS NULL AND (sa.expires_at IS NULL OR sa.expires_at > now())
           ELSE true
       END)::boolean AS owner_active,
       (u.totp_secret_enc IS NOT NULL OR EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = t.user_id))::boolean AS owner_has_mfa,
       sa.allowed_cidrs::text[] AS allowed_cidrs,
       COALESCE(sa.kind = 'agent', false)::boolean AS agent,
       COALESCE(sa.agent_group, '')::text AS agent_group,
       COALESCE(sa.supervisor_user_id, 0)::bigint AS supervisor_user_id,
       COALESCE(sa.write_without_confirmation, false)::boolean AS write_without_confirmation,
       sm.role AS supervisor_role, COALESCE(sm.visitor_data, false)::boolean AS supervisor_visitor_data,
       COALESCE(su.status = 'active', false)::boolean AS supervisor_active
FROM t
LEFT JOIN users u ON u.id = t.user_id
LEFT JOIN service_accounts sa ON sa.id = t.service_account_id
LEFT JOIN memberships sm ON sa.kind = 'agent' AND sm.org_id = t.org_id AND sm.user_id = sa.supervisor_user_id
LEFT JOIN users su ON sa.kind = 'agent' AND su.id = sa.supervisor_user_id;

-- TokenHashByID is the hash of a token of the scoped org (TokenByHash then reads it): an approved MCP change loads the
-- current rights of the token that asked for it.
-- name: TokenHashByID :one
SELECT token_hash FROM api_tokens WHERE id = $1;

-- name: SetWriteWithoutConfirmation :execrows
UPDATE service_accounts SET write_without_confirmation = sqlc.arg(enabled) WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id);

-- name: RevokeToken :execrows
UPDATE api_tokens SET revoked_at = now() WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL;

-- name: UnownedTokens :many
SELECT id, org_id, name, scopes FROM api_tokens
WHERE kind = 'service' AND service_account_id IS NULL AND user_id IS NULL ORDER BY id;

-- name: CreateLegacyServiceAccount :one
INSERT INTO service_accounts (org_id, name, kind, role, description)
VALUES ($1, $2, 'legacy', 'admin', 'Created from a scaffold token (migration M2)')
RETURNING id;

-- name: AssignTokenOwner :execrows
UPDATE api_tokens SET service_account_id = $2, scopes_v2 = $3
WHERE id = $1 AND service_account_id IS NULL AND user_id IS NULL;

-- IAM HTTP layer (6b).

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: SetInstanceAdmin :exec
UPDATE users SET is_instance_admin = true WHERE id = $1;

-- name: SetUserInstanceAdmin :execrows
UPDATE users SET is_instance_admin = sqlc.arg(admin) WHERE id = sqlc.arg(id);

-- name: ListOrgNames :many
SELECT id, name FROM orgs ORDER BY lower(name), id;

-- name: OrgIDs :many
SELECT id FROM orgs ORDER BY id;

-- name: UpdateUserProfile :execrows
UPDATE users SET name = $2, locale = $3 WHERE id = $1;

-- CreateLink also purges links that expired more than a day ago. A new setup link replaces the open ones of earlier
-- starts (created more than 5 minutes ago), so only the latest logged setup URLs work; pods of one rollout keep theirs.
-- name: CreateLink :exec
WITH purge AS (DELETE FROM auth_links WHERE expires_at < now() - interval '1 day'
                  OR ($2::text = 'setup' AND purpose = 'setup' AND used_at IS NULL AND created_at < now() - interval '5 minutes'))
INSERT INTO auth_links (token_hash, purpose, user_id, expires_at) VALUES ($1, $2, sqlc.narg(user_id), $3);

-- UseLink consumes an open link of one of the given purposes (single use, also across pods).
-- name: UseLink :one
UPDATE auth_links SET used_at = now()
WHERE token_hash = $1 AND purpose = ANY(sqlc.arg(purposes)::text[]) AND used_at IS NULL AND expires_at > now()
RETURNING purpose, COALESCE(user_id, 0)::bigint AS user_id;

-- name: DeletePasskey :execrows
DELETE FROM webauthn_credentials WHERE user_id = $1 AND id = $2;

-- name: RenamePasskey :execrows
UPDATE webauthn_credentials SET name = $3 WHERE user_id = $1 AND id = $2;

-- name: CountRecoveryCodes :one
SELECT count(*) FROM recovery_codes WHERE user_id = $1 AND used_at IS NULL;

-- name: SetUserStatus :execrows
UPDATE users SET status = $2 WHERE id = $1;

-- name: ListSessions :many
SELECT id, auth_method, aal, auth_time, created_at, last_seen_at, expires_at,
       COALESCE(ip_prefix::text, '')::text AS ip_prefix, user_agent, idp_mfa
FROM sessions
WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > now() AND last_seen_at > now() - interval '24 hours'
ORDER BY last_seen_at DESC, id DESC;

-- name: RevokeUserSession :execrows
UPDATE sessions SET revoked_at = now() WHERE user_id = $1 AND id = $2 AND revoked_at IS NULL;

-- ListTokens lists unrevoked tokens; every filter is optional.
-- name: ListTokens :many
SELECT t.id, t.org_id, t.name, t.kind, COALESCE(t.user_id, 0)::bigint AS user_id,
       COALESCE(t.service_account_id, 0)::bigint AS service_account_id, t.scopes, t.scopes_v2, t.site_ids, t.last4,
       COALESCE(t.created_by, 0)::bigint AS created_by, t.created_at, t.last_used_at, t.expires_at, t.restrictions,
       COALESCE(t.oauth_client_id, '')::text AS oauth_client_id, t.client_jwks
FROM api_tokens t
WHERE t.revoked_at IS NULL
  AND (sqlc.narg(org_id)::int IS NULL OR t.org_id = sqlc.narg(org_id)::int)
  AND (sqlc.narg(user_id)::bigint IS NULL OR t.user_id = sqlc.narg(user_id)::bigint)
  AND (sqlc.narg(service_account_id)::bigint IS NULL OR t.service_account_id = sqlc.narg(service_account_id)::bigint)
ORDER BY t.id;

-- name: RevokePersonalToken :execrows
UPDATE api_tokens SET revoked_at = now() WHERE user_id = $1 AND id = $2 AND kind = 'personal' AND revoked_at IS NULL;

-- name: RevokePersonalTokensSince :exec
UPDATE api_tokens SET revoked_at = now()
WHERE user_id = $1 AND kind = 'personal' AND created_at >= sqlc.arg(since) AND revoked_at IS NULL;

-- name: ListMembers :many
SELECT u.id, u.email, u.name, u.email_verified_at, u.last_login_at, u.status, u.locale,
       (u.totp_secret_enc IS NOT NULL OR EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id))::boolean AS has_mfa,
       m.role, m.visitor_data, m.created_at
FROM memberships m JOIN users u ON u.id = m.user_id
WHERE m.org_id = $1 ORDER BY u.email;

-- name: UpdateMembership :execrows
UPDATE memberships SET role = $3, visitor_data = $4 WHERE org_id = $1 AND user_id = $2;

-- name: RevokeInvitationsBy :execrows
UPDATE invitations SET revoked_at = now()
WHERE org_id = $1 AND invited_by = $2 AND role = ANY(sqlc.arg(roles)::text[]) AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: RevokeMemberTokens :execrows
UPDATE api_tokens SET revoked_at = now() WHERE org_id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: CreatedServiceAccounts :many
SELECT id, role FROM service_accounts WHERE org_id = $1 AND created_by = $2 AND disabled_at IS NULL ORDER BY id;

-- name: DisableCreatedServiceAccounts :many
UPDATE service_accounts SET disabled_at = now()
WHERE org_id = $1 AND created_by = $2 AND disabled_at IS NULL RETURNING id;

-- name: ReassignCreatedServiceAccounts :many
UPDATE service_accounts SET created_by = sqlc.arg(new_owner)
WHERE org_id = sqlc.arg(org_id) AND created_by = sqlc.arg(user_id) AND disabled_at IS NULL RETURNING id;

-- name: DeleteMembership :execrows
DELETE FROM memberships WHERE org_id = $1 AND user_id = $2;

-- name: UpsertUserSiteGrant :exec
INSERT INTO site_grants (org_id, site_id, user_id, role, visitor_data, created_by)
VALUES ($1, $2, $3, $4, $5, sqlc.narg(created_by))
ON CONFLICT (site_id, user_id) WHERE user_id IS NOT NULL
DO UPDATE SET role = EXCLUDED.role, visitor_data = EXCLUDED.visitor_data;

-- name: DeleteUserSiteGrant :execrows
DELETE FROM site_grants WHERE org_id = $1 AND site_id = $2 AND user_id = $3;

-- name: ListInvitations :many
SELECT id, org_id, email, role, visitor_data, site_grants, delivery, COALESCE(invited_by, 0)::bigint AS invited_by,
       created_at, expires_at
FROM invitations WHERE org_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
ORDER BY id;

-- name: ListServiceAccounts :many
SELECT id, org_id, name, description, kind, role, visitor_data, expires_at, disabled_at,
       COALESCE(created_by, 0)::bigint AS created_by, created_at, agent_group,
       COALESCE(supervisor_user_id, 0)::bigint AS supervisor_user_id, allowed_cidrs::text[] AS allowed_cidrs,
       write_without_confirmation
FROM service_accounts WHERE org_id = $1 ORDER BY id;

-- name: UpdateServiceAccount :execrows
UPDATE service_accounts SET name = $3, description = $4, role = $5, visitor_data = $6, disabled_at = sqlc.narg(disabled_at),
    agent_group = sqlc.arg(agent_group), supervisor_user_id = sqlc.narg(supervisor_user_id),
    allowed_cidrs = sqlc.narg(allowed_cidrs)::cidr[]
WHERE org_id = $1 AND id = $2;

-- RevokeAgentTokens revokes every token of the org's agent service accounts ("Revoke all" on AI access).
-- name: RevokeAgentTokens :execrows
UPDATE api_tokens t SET revoked_at = now()
FROM service_accounts sa
WHERE sa.id = t.service_account_id AND sa.org_id = $1 AND sa.kind = 'agent' AND t.org_id = $1 AND t.revoked_at IS NULL;

-- name: DeleteServiceAccount :execrows
DELETE FROM service_accounts WHERE org_id = $1 AND id = $2;

-- name: UpdateOrgPolicy :execrows
UPDATE org_policies SET mfa_required = $2, session_idle_minutes = $3, session_max_hours = $4, token_max_days = $5,
    allow_non_expiring_tokens = $6, mcp_enabled = $7, mcp_scope_ceiling = $8, mcp_deny_classes = $9,
    updated_at = now(),
    updated_by = sqlc.narg(updated_by)
WHERE org_id = $1;

-- name: InsertAuditEvent :exec
INSERT INTO audit_events (org_id, actor_type, actor_id, actor_label, credential_type, credential_id, oauth_client_id, action,
    target_type, target_id, site_id, outcome, ip, user_agent, request_id, details)
VALUES (sqlc.narg(org_id), sqlc.arg(actor_type), sqlc.narg(actor_id), sqlc.arg(actor_label), sqlc.narg(credential_type),
    sqlc.narg(credential_id), sqlc.narg(oauth_client_id), sqlc.arg(action), sqlc.narg(target_type), sqlc.narg(target_id),
    sqlc.narg(site_id), sqlc.arg(outcome), CAST(sqlc.narg(ip)::text AS inet), sqlc.narg(user_agent), sqlc.narg(request_id),
    sqlc.arg(details));

-- ListAuditEvents is one page of an org's audit log, newest first, keyset-paginated on (occurred_at, id) (§6.5).
-- org_id and a bounded time range are always set, so only the matching monthly partitions are scanned (runtime
-- partition pruning) through audit_events_org_time_idx. Actor names come from the current user or service account
-- (gone after deletion; actor_label keeps the email or name at the time).
-- name: ListAuditEvents :many
SELECT e.id, e.occurred_at, e.actor_type, COALESCE(e.actor_id, 0)::bigint AS actor_id, e.actor_label,
       COALESCE(e.credential_type, '')::text AS credential_type, COALESCE(e.credential_id, 0)::bigint AS credential_id,
       COALESCE(e.oauth_client_id, '')::text AS oauth_client_id, e.action,
       COALESCE(e.target_type, '')::text AS target_type, COALESCE(e.target_id, '')::text AS target_id,
       COALESCE(e.site_id, 0)::integer AS site_id, e.outcome, COALESCE(abbrev(e.ip), '')::text AS ip,
       COALESCE(e.user_agent, '')::text AS user_agent, COALESCE(e.request_id, '')::text AS request_id, e.details,
       COALESCE(u.name, sa.name, '')::text AS actor_name, COALESCE(e.org_id, 0)::integer AS org_id, COALESCE(o.name, '')::text AS org_name
FROM audit_events e
LEFT JOIN users u ON e.actor_type = 'user' AND u.id = e.actor_id
LEFT JOIN service_accounts sa ON e.actor_type = 'service_account' AND sa.id = e.actor_id AND sa.org_id = e.org_id
LEFT JOIN orgs o ON o.id = e.org_id
WHERE e.org_id = sqlc.arg(org_id)
  AND e.occurred_at >= sqlc.arg(from_at) AND e.occurred_at < sqlc.arg(to_at)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (e.occurred_at, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::bigint))
  AND (sqlc.narg(actor_type)::text IS NULL OR e.actor_type = sqlc.narg(actor_type)::text)
  AND (sqlc.narg(actor_id)::bigint IS NULL OR e.actor_id = sqlc.narg(actor_id)::bigint)
  AND (sqlc.narg(actor)::text IS NULL OR e.actor_label ILIKE sqlc.narg(actor)::text
       OR u.name ILIKE sqlc.narg(actor)::text OR sa.name ILIKE sqlc.narg(actor)::text)
  AND (sqlc.narg(token_id)::bigint IS NULL OR (e.credential_id = sqlc.narg(token_id)::bigint
       AND e.credential_type IN ('personal_token', 'service_token', 'legacy_token')))
  AND (sqlc.narg(grant_id)::bigint IS NULL OR (e.credential_id = sqlc.narg(grant_id)::bigint AND e.credential_type = 'oauth'))
  AND (sqlc.narg(action)::text IS NULL OR starts_with(e.action, sqlc.narg(action)::text))
  AND (sqlc.narg(target_type)::text IS NULL OR e.target_type = sqlc.narg(target_type)::text)
  AND (sqlc.narg(target_id)::text IS NULL OR e.target_id = sqlc.narg(target_id)::text)
  AND (sqlc.narg(site_id)::integer IS NULL OR e.site_id = sqlc.narg(site_id)::integer)
  AND (sqlc.narg(outcomes)::text[] IS NULL OR e.outcome = ANY(sqlc.narg(outcomes)::text[]))
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT sqlc.arg(row_limit);

-- ListInstanceAuditEvents is ListAuditEvents across every org plus the instance-level rows (org_id NULL), for
-- instance admins only; org_id narrows it to one org. Pruned by time range; ordered through
-- audit_events_time_idx. Same columns as ListAuditEvents, so the rows convert.
-- name: ListInstanceAuditEvents :many
SELECT e.id, e.occurred_at, e.actor_type, COALESCE(e.actor_id, 0)::bigint AS actor_id, e.actor_label,
       COALESCE(e.credential_type, '')::text AS credential_type, COALESCE(e.credential_id, 0)::bigint AS credential_id,
       COALESCE(e.oauth_client_id, '')::text AS oauth_client_id, e.action,
       COALESCE(e.target_type, '')::text AS target_type, COALESCE(e.target_id, '')::text AS target_id,
       COALESCE(e.site_id, 0)::integer AS site_id, e.outcome, COALESCE(abbrev(e.ip), '')::text AS ip,
       COALESCE(e.user_agent, '')::text AS user_agent, COALESCE(e.request_id, '')::text AS request_id, e.details,
       COALESCE(u.name, sa.name, '')::text AS actor_name, COALESCE(e.org_id, 0)::integer AS org_id, COALESCE(o.name, '')::text AS org_name
FROM audit_events e
LEFT JOIN users u ON e.actor_type = 'user' AND u.id = e.actor_id
LEFT JOIN service_accounts sa ON e.actor_type = 'service_account' AND sa.id = e.actor_id AND sa.org_id = e.org_id
LEFT JOIN orgs o ON o.id = e.org_id
WHERE (sqlc.narg(org_id)::integer IS NULL OR e.org_id = sqlc.narg(org_id)::integer)
  AND e.occurred_at >= sqlc.arg(from_at) AND e.occurred_at < sqlc.arg(to_at)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (e.occurred_at, e.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::bigint))
  AND (sqlc.narg(actor_type)::text IS NULL OR e.actor_type = sqlc.narg(actor_type)::text)
  AND (sqlc.narg(actor_id)::bigint IS NULL OR e.actor_id = sqlc.narg(actor_id)::bigint)
  AND (sqlc.narg(actor)::text IS NULL OR e.actor_label ILIKE sqlc.narg(actor)::text
       OR u.name ILIKE sqlc.narg(actor)::text OR sa.name ILIKE sqlc.narg(actor)::text)
  AND (sqlc.narg(token_id)::bigint IS NULL OR (e.credential_id = sqlc.narg(token_id)::bigint
       AND e.credential_type IN ('personal_token', 'service_token', 'legacy_token')))
  AND (sqlc.narg(grant_id)::bigint IS NULL OR (e.credential_id = sqlc.narg(grant_id)::bigint AND e.credential_type = 'oauth'))
  AND (sqlc.narg(action)::text IS NULL OR starts_with(e.action, sqlc.narg(action)::text))
  AND (sqlc.narg(target_type)::text IS NULL OR e.target_type = sqlc.narg(target_type)::text)
  AND (sqlc.narg(target_id)::text IS NULL OR e.target_id = sqlc.narg(target_id)::text)
  AND (sqlc.narg(site_id)::integer IS NULL OR e.site_id = sqlc.narg(site_id)::integer)
  AND (sqlc.narg(outcomes)::text[] IS NULL OR e.outcome = ANY(sqlc.narg(outcomes)::text[]))
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT sqlc.arg(row_limit);

-- TruncateAuditIPs keeps only the /24 (IPv4) or /48 (IPv6) of addresses recorded before cutoff (§4.8).
-- name: TruncateAuditIPs :execrows
UPDATE audit_events SET ip = network(set_masklen(ip, CASE WHEN family(ip) = 4 THEN 24 ELSE 48 END))::inet
WHERE occurred_at < sqlc.arg(cutoff) AND ip IS NOT NULL
  AND masklen(ip) = CASE WHEN family(ip) = 4 THEN 32 ELSE 128 END;

-- name: CountOrgs :one
SELECT count(*) FROM orgs;

-- name: OrgUserSiteGrants :many
SELECT user_id, site_id, role, visitor_data FROM site_grants WHERE org_id = $1 AND user_id IS NOT NULL ORDER BY site_id;

-- name: SetTokenRestrictions :execrows
UPDATE api_tokens SET restrictions = $3 WHERE org_id = $1 AND id = $2 AND revoked_at IS NULL;

-- TokenClientOrg is the org of an agent's OAuth client in any org, 0 if unknown (adnek_token_client_org, migration
-- 00119); TokenHashByClientID then reads it scoped to that org.
-- name: TokenClientOrg :one
SELECT COALESCE(adnek_token_client_org(sqlc.arg(client_id)::text), 0)::integer AS org_id;

-- name: TokenHashByClientID :one
SELECT token_hash FROM api_tokens WHERE oauth_client_id = sqlc.arg(client_id)::text;

-- RotateClientCredential replaces the secret (its hash) and the public keys of a live OAuth client of the org.
-- name: RotateClientCredential :execrows
UPDATE api_tokens SET token_hash = sqlc.arg(token_hash), client_jwks = sqlc.narg(client_jwks)
WHERE org_id = sqlc.arg(org_id) AND id = sqlc.arg(id) AND oauth_client_id IS NOT NULL AND revoked_at IS NULL;
