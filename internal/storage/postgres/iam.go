package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// The IAM store implements iam.Store. It imports iam and authz for their row and grant types only.
var _ iam.Store = (*DB)(nil)

// iamErr maps pgx/Postgres errors to iam errors: no rows → ErrNotFound, unique → ErrConflict,
// foreign key → ErrNotFound, last-owner trigger → ErrLastOwner.
func iamErr(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return iam.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.ConstraintName == "memberships_keep_owner":
			return iam.ErrLastOwner
		case pgErr.Code == "23505":
			return fmt.Errorf("%s: %w", op, iam.ErrConflict)
		case pgErr.Code == "23503":
			return fmt.Errorf("%s: %w", op, iam.ErrNotFound)
		}
	}
	return fmt.Errorf("%s: %w", op, err)
}

// one turns "0 rows affected" into ErrNotFound.
func one(op string, n int64, err error) error {
	if err != nil {
		return iamErr(op, err)
	}
	if n == 0 {
		return iam.ErrNotFound
	}
	return nil
}

func nullID(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: v != 0} }

func nullText(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }

func orgID32(id uint32) (int32, error) {
	oid, err := dbID(id)
	if err != nil {
		return 0, iam.ErrNotFound
	}
	return oid, nil
}

func (db *DB) CreateUser(ctx context.Context, u iam.User) (iam.User, error) {
	r, err := db.q.CreateUser(ctx, pgdb.CreateUserParams{
		Email: u.Email, EmailVerifiedAt: u.EmailVerifiedAt, Name: u.Name, PasswordHash: nullText(u.PasswordHash),
		Status: u.Status, Locale: u.Locale,
	})
	if err != nil {
		return iam.User{}, iamErr("create user", err)
	}
	u.ID, u.CreatedAt = r.ID, r.CreatedAt
	return u, nil
}

func user(r pgdb.UserByEmailRow) iam.User {
	return iam.User{
		ID: r.ID, Email: r.Email, EmailVerifiedAt: r.EmailVerifiedAt, Name: r.Name, PasswordHash: r.PasswordHash,
		TOTPSecretEnc: r.TotpSecretEnc, HasPasskey: r.HasPasskey, IsInstanceAdmin: r.IsInstanceAdmin, Status: r.Status,
		Locale: r.Locale, CreatedAt: r.CreatedAt, LastLoginAt: r.LastLoginAt,
	}
}

func (db *DB) UserByEmail(ctx context.Context, email string) (iam.User, error) {
	r, err := db.q.UserByEmail(ctx, email)
	if err != nil {
		return iam.User{}, iamErr("user by email", err)
	}
	return user(r), nil
}

func (db *DB) UserByID(ctx context.Context, id int64) (iam.User, error) {
	r, err := db.q.UserByID(ctx, id)
	if err != nil {
		return iam.User{}, iamErr("user by id", err)
	}
	return user(pgdb.UserByEmailRow(r)), nil
}

func (db *DB) SetPasswordHash(ctx context.Context, userID int64, hash string) error {
	n, err := db.q.SetPasswordHash(ctx, pgdb.SetPasswordHashParams{ID: userID, PasswordHash: nullText(hash)})
	return one("set password", n, err)
}

func (db *DB) MarkEmailVerified(ctx context.Context, userID int64) error {
	n, err := db.q.MarkEmailVerified(ctx, userID)
	return one("verify email", n, err)
}

func (db *DB) SetTOTP(ctx context.Context, userID int64, secretEnc []byte, step int64) error {
	p := pgdb.SetTOTPParams{ID: userID, Secret: secretEnc}
	if secretEnc != nil {
		p.Step = pgtype.Int8{Int64: step, Valid: true}
	}
	n, err := db.q.SetTOTP(ctx, p)
	return one("set totp", n, err)
}

func (db *DB) ConsumeTOTPStep(ctx context.Context, userID, step int64) (bool, error) {
	n, err := db.q.ConsumeTOTPStep(ctx, pgdb.ConsumeTOTPStepParams{ID: userID, Step: pgtype.Int8{Int64: step, Valid: true}})
	return n == 1, iamErr("consume totp step", err)
}

func (db *DB) ReplaceRecoveryCodes(ctx context.Context, userID int64, hashes [][]byte) error {
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if err := q.DeleteRecoveryCodes(ctx, userID); err != nil {
			return iamErr("delete recovery codes", err)
		}
		for _, h := range hashes {
			if err := q.InsertRecoveryCode(ctx, pgdb.InsertRecoveryCodeParams{UserID: userID, CodeHash: h}); err != nil {
				return iamErr("insert recovery code", err)
			}
		}
		return nil
	})
}

func (db *DB) UseRecoveryCode(ctx context.Context, userID int64, hash []byte) (bool, error) {
	n, err := db.q.UseRecoveryCode(ctx, pgdb.UseRecoveryCodeParams{UserID: userID, CodeHash: hash})
	return n == 1, iamErr("use recovery code", err)
}

func (db *DB) AddPasskey(ctx context.Context, p iam.Passkey) (iam.Passkey, error) {
	var aaguid pgtype.UUID
	if id, err := uuid.FromBytes(p.AAGUID); err == nil {
		aaguid = pgtype.UUID{Bytes: id, Valid: true}
	}
	if p.Transports == nil {
		p.Transports = []string{}
	}
	r, err := db.q.AddPasskey(ctx, pgdb.AddPasskeyParams{
		UserID: p.UserID, CredentialID: p.CredentialID, PublicKey: p.PublicKey, SignCount: int64(p.SignCount),
		Aaguid: aaguid, Transports: p.Transports, BackupEligible: p.BackupEligible, BackupState: p.BackupState,
		UvInitialized: p.UVInitialized, Name: p.Name,
	})
	if err != nil {
		return iam.Passkey{}, iamErr("add passkey", err)
	}
	p.ID, p.CreatedAt = r.ID, r.CreatedAt
	return p, nil
}

func (db *DB) ListPasskeys(ctx context.Context, userID int64) ([]iam.Passkey, error) {
	rows, err := db.q.ListPasskeys(ctx, userID)
	if err != nil {
		return nil, iamErr("list passkeys", err)
	}
	out := make([]iam.Passkey, len(rows))
	for i, r := range rows {
		var aaguid []byte
		if id, err := uuid.Parse(r.Aaguid); err == nil {
			aaguid = id[:]
		}
		out[i] = iam.Passkey{
			ID: r.ID, UserID: r.UserID, CredentialID: r.CredentialID, PublicKey: r.PublicKey, SignCount: uint32(r.SignCount),
			AAGUID: aaguid, Transports: r.Transports, BackupEligible: r.BackupEligible, BackupState: r.BackupState,
			UVInitialized: r.UvInitialized, Name: r.Name, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt,
		}
	}
	return out, nil
}

func (db *DB) UpdatePasskeyUse(ctx context.Context, credentialID []byte, signCount uint32, backupState, uvInitialized bool) error {
	n, err := db.q.UpdatePasskeyUse(ctx, pgdb.UpdatePasskeyUseParams{
		CredentialID: credentialID, SignCount: int64(signCount), BackupState: backupState, UvInitialized: uvInitialized,
	})
	return one("update passkey", n, err)
}

func (db *DB) CreateSession(ctx context.Context, s iam.Session) (iam.Session, error) {
	r, err := db.q.CreateSession(ctx, pgdb.CreateSessionParams{
		TokenHash: s.TokenHash, UserID: s.UserID, AuthMethod: s.AuthMethod, Aal: int16(s.AAL), AuthTime: s.AuthTime,
		ExpiresAt: s.ExpiresAt, IpPrefix: nullText(s.IPPrefix), UserAgent: s.UserAgent, SsoConnectionID: nullID(s.SSOConnectionID),
		IdpMfa: s.IDPMFA, AalFromIdp: s.AALFromIdP,
	})
	if err != nil {
		return iam.Session{}, iamErr("create session", err)
	}
	s.ID, s.CreatedAt, s.LastSeenAt = r.ID, r.CreatedAt, r.LastSeenAt
	return s, nil
}

func (db *DB) SessionByHash(ctx context.Context, hash []byte) (iam.Session, error) {
	r, err := db.q.SessionByHash(ctx, hash)
	if err != nil {
		return iam.Session{}, iamErr("session by hash", err)
	}
	return iam.Session{
		ID: r.ID, TokenHash: r.TokenHash, UserID: r.UserID, AuthMethod: r.AuthMethod, AAL: uint8(r.Aal), AuthTime: r.AuthTime,
		CreatedAt: r.CreatedAt, LastSeenAt: r.LastSeenAt, ExpiresAt: r.ExpiresAt, IPPrefix: r.IpPrefix, UserAgent: r.UserAgent,
		RevokedAt: r.RevokedAt, SSOConnectionID: r.SsoConnectionID, SSOOrgID: uint32(r.SsoOrgID), IDPMFA: r.IdpMfa,
		AALFromIdP: r.AalFromIdp,
	}, nil
}

func (db *DB) TouchSession(ctx context.Context, id int64) error {
	return iamErr("touch session", db.q.TouchSession(ctx, id))
}

func (db *DB) TouchSessionOrg(ctx context.Context, sessionID int64, orgID uint32) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	return iamErr("touch session org", db.q.TouchSessionOrg(ctx, pgdb.TouchSessionOrgParams{SessionID: sessionID, OrgID: oid}))
}

func (db *DB) SessionOrgActivity(ctx context.Context, sessionID int64) (map[uint32]time.Time, error) {
	rows, err := db.q.SessionOrgActivity(ctx, sessionID)
	if err != nil {
		return nil, iamErr("session org activity", err)
	}
	out := make(map[uint32]time.Time, len(rows))
	for _, r := range rows {
		out[uint32(r.OrgID)] = r.LastSeenAt
	}
	return out, nil
}

func (db *DB) RevokeSession(ctx context.Context, id int64) error {
	return iamErr("revoke session", db.q.RevokeSession(ctx, id))
}

func (db *DB) RevokeUserSessions(ctx context.Context, userID, exceptID int64) error {
	return iamErr("revoke sessions", db.q.RevokeUserSessions(ctx, pgdb.RevokeUserSessionsParams{UserID: userID, ExceptID: exceptID}))
}

func (db *DB) CreateLoginAttempt(ctx context.Context, hash []byte, userID int64, expiresAt time.Time) error {
	return iamErr("create login attempt", db.q.CreateLoginAttempt(ctx, pgdb.CreateLoginAttemptParams{TokenHash: hash, UserID: userID, ExpiresAt: expiresAt}))
}

func (db *DB) LoginAttemptByHash(ctx context.Context, hash []byte) (iam.LoginAttempt, error) {
	r, err := db.q.LoginAttemptByHash(ctx, hash)
	if err != nil {
		return iam.LoginAttempt{}, iamErr("login attempt", err)
	}
	return iam.LoginAttempt{UserID: r.UserID, Failures: int(r.Failures), ExpiresAt: r.ExpiresAt}, nil
}

func (db *DB) TryLoginAttempt(ctx context.Context, hash []byte, maxTries int) (iam.LoginAttempt, error) {
	r, err := db.q.TryLoginAttempt(ctx, pgdb.TryLoginAttemptParams{TokenHash: hash, MaxTries: int32(maxTries)})
	if err != nil {
		return iam.LoginAttempt{}, iamErr("try login attempt", err)
	}
	return iam.LoginAttempt{UserID: r.UserID, Failures: int(r.Failures)}, nil
}

func (db *DB) DeleteLoginAttempt(ctx context.Context, hash []byte) error {
	n, err := db.q.DeleteLoginAttempt(ctx, hash)
	if err == nil && n == 0 {
		return iam.ErrNotFound
	}
	return iamErr("delete login attempt", err)
}

func policy(r pgdb.OrgPolicyRow) authz.OrgPolicy {
	return authz.OrgPolicy{
		MFARequired: r.MfaRequired, SessionIdleMinutes: int(r.SessionIdleMinutes), SessionMaxHours: int(r.SessionMaxHours),
		TokenMaxDays: int(r.TokenMaxDays), AllowNonExpiringTokens: r.AllowNonExpiringTokens, MCPEnabled: r.McpEnabled,
		MCPScopeCeiling: perms(r.McpScopeCeiling),
		MCPDenyClasses:  r.McpDenyClasses,
	}
}

func (db *DB) OrgPolicy(ctx context.Context, orgID uint32) (authz.OrgPolicy, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return authz.OrgPolicy{}, err
	}
	r, err := db.q.OrgPolicy(ctx, oid)
	if err != nil {
		return authz.OrgPolicy{}, iamErr("org policy", err)
	}
	return policy(r), nil
}

func (db *DB) AddMembership(ctx context.Context, orgID uint32, userID int64, m authz.Membership, createdBy int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	return iamErr("add membership", db.q.AddMembership(ctx, pgdb.AddMembershipParams{
		OrgID: oid, UserID: userID, Role: string(m.Role), VisitorData: m.VisitorData, CreatedBy: nullID(createdBy),
	}))
}

func (db *DB) Membership(ctx context.Context, orgID uint32, userID int64) (authz.Membership, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return authz.Membership{}, err
	}
	r, err := db.q.Membership(ctx, pgdb.MembershipParams{OrgID: oid, UserID: userID})
	if err != nil {
		return authz.Membership{}, iamErr("membership", err)
	}
	return authz.Membership{Role: authz.OrgRole(r.Role), VisitorData: r.VisitorData}, nil
}

func siteGrants(rows []pgdb.UserSiteGrantsRow) map[uint32]authz.SiteGrant {
	out := make(map[uint32]authz.SiteGrant, len(rows))
	for _, r := range rows {
		out[uint32(r.SiteID)] = authz.SiteGrant{OrgID: uint32(r.OrgID), Role: authz.SiteRole(r.Role), VisitorData: r.VisitorData}
	}
	return out
}

// UserGrants loads memberships, site grants and the policies of the user's orgs.
// ponytail: four indexed queries, each through a SECURITY DEFINER function keyed by the user (migration 00044); fold
// them into one auth_load_principal function if the round trips show up in profiles.
func (db *DB) UserGrants(ctx context.Context, userID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	// Every org of the user, also from inside an org-scoped request: the queries run in pre-org functions (00044).
	ms, err := db.q.UserMemberships(ctx, userID)
	if err != nil {
		return authz.Grants{}, nil, iamErr("user memberships", err)
	}
	sg, err := db.q.UserSiteGrants(ctx, userID)
	if err != nil {
		return authz.Grants{}, nil, iamErr("user site grants", err)
	}
	ps, err := db.q.UserOrgPolicies(ctx, userID)
	if err != nil {
		return authz.Grants{}, nil, iamErr("user policies", err)
	}
	g := authz.Grants{Orgs: make(map[uint32]authz.Membership, len(ms)), Sites: siteGrants(sg)}
	for _, m := range ms {
		g.Orgs[uint32(m.OrgID)] = authz.Membership{Role: authz.OrgRole(m.Role), VisitorData: m.VisitorData}
	}
	pols := make(map[uint32]authz.OrgPolicy, len(ps))
	for _, p := range ps {
		pols[uint32(p.OrgID)] = policy(pgdb.OrgPolicyRow(p))
	}
	if err := db.ssoPolicies(ctx, userID, pols); err != nil { // sso.go
		return authz.Grants{}, nil, err
	}
	return g, pols, nil
}

// ServiceAccountGrants loads the account's role in its org, its site grants and the org policy.
// A disabled or expired account has no grants (its tokens are rejected before this is called anyway).
func (db *DB) ServiceAccountGrants(ctx context.Context, saID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	var (
		orgID int32
		role  string
		vd    bool
	)
	err := db.Pool.QueryRow(ctx, `SELECT org_id, role, visitor_data FROM service_accounts
		WHERE id = $1 AND disabled_at IS NULL AND (expires_at IS NULL OR expires_at > now())`, saID).Scan(&orgID, &role, &vd)
	if err != nil {
		return authz.Grants{}, nil, iamErr("service account", err)
	}
	sg, err := db.q.ServiceAccountSiteGrants(ctx, nullID(saID))
	if err != nil {
		return authz.Grants{}, nil, iamErr("service account site grants", err)
	}
	rows := make([]pgdb.UserSiteGrantsRow, len(sg))
	for i, r := range sg {
		rows[i] = pgdb.UserSiteGrantsRow(r)
	}
	pol, err := db.OrgPolicy(ctx, uint32(orgID))
	if err != nil {
		return authz.Grants{}, nil, err
	}
	return authz.Grants{
		Orgs:  map[uint32]authz.Membership{uint32(orgID): {Role: authz.OrgRole(role), VisitorData: vd}},
		Sites: siteGrants(rows),
	}, map[uint32]authz.OrgPolicy{uint32(orgID): pol}, nil
}

func (db *DB) CreateInvitation(ctx context.Context, inv iam.Invitation) (iam.Invitation, error) {
	oid, err := orgID32(inv.OrgID)
	if err != nil {
		return iam.Invitation{}, err
	}
	r, err := db.q.CreateInvitation(ctx, pgdb.CreateInvitationParams{
		OrgID: oid, Email: inv.Email, Role: string(inv.Role), VisitorData: inv.VisitorData, SiteGrants: inv.SiteGrantsJSON(),
		Delivery: inv.Delivery, TokenHash: inv.TokenHash, InvitedBy: nullID(inv.InvitedBy), ExpiresAt: inv.ExpiresAt,
	})
	if err != nil {
		return iam.Invitation{}, iamErr("create invitation", err)
	}
	inv.ID, inv.CreatedAt = r.ID, r.CreatedAt
	return inv, nil
}

func (db *DB) InvitationByHash(ctx context.Context, hash []byte) (iam.Invitation, error) {
	r, err := db.q.InvitationByHash(ctx, hash)
	if err != nil {
		return iam.Invitation{}, iamErr("invitation", err)
	}
	inv := iam.Invitation{
		ID: r.ID, OrgID: uint32(r.OrgID), Email: r.Email, Role: authz.OrgRole(r.Role), VisitorData: r.VisitorData,
		Delivery: r.Delivery, TokenHash: r.TokenHash, InvitedBy: r.InvitedBy, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
		AcceptedAt: r.AcceptedAt, RevokedAt: r.RevokedAt,
	}
	if err := json.Unmarshal(r.SiteGrants, &inv.SiteGrants); err != nil {
		return iam.Invitation{}, fmt.Errorf("invitation site grants: %w", err)
	}
	return inv, nil
}

// AcceptInvitation marks the invitation accepted, adds the membership and site grants and verifies the email,
// all in one transaction. A sites FK violation (site deleted or of another org) aborts it.
func (db *DB) AcceptInvitation(ctx context.Context, inv iam.Invitation, userID int64, verifyEmail bool) error {
	oid, err := orgID32(inv.OrgID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.MarkInvitationAccepted(ctx, pgdb.MarkInvitationAcceptedParams{ID: inv.ID, UserID: nullID(userID)})
		if err != nil {
			return iamErr("accept invitation", err)
		}
		if n == 0 {
			return iam.ErrInvitationInvalid
		}
		if err := q.AddMembership(ctx, pgdb.AddMembershipParams{
			OrgID: oid, UserID: userID, Role: string(inv.Role), VisitorData: inv.VisitorData, CreatedBy: nullID(inv.InvitedBy),
		}); err != nil {
			return iamErr("add membership", err)
		}
		for _, g := range inv.SiteGrants {
			sid, err := orgID32(g.SiteID)
			if err != nil {
				return err
			}
			if err := q.InsertSiteGrant(ctx, pgdb.InsertSiteGrantParams{
				OrgID: oid, SiteID: sid, UserID: nullID(userID), Role: string(g.Role), VisitorData: g.VisitorData,
				CreatedBy: nullID(inv.InvitedBy),
			}); err != nil {
				return iamErr("add site grant", err)
			}
		}
		if verifyEmail {
			if _, err := q.MarkEmailVerified(ctx, userID); err != nil {
				return iamErr("verify email", err)
			}
		}
		return nil
	})
}

func (db *DB) RevokeInvitation(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.RevokeInvitation(ctx, pgdb.RevokeInvitationParams{OrgID: oid, ID: id})
	return one("revoke invitation", n, err)
}

func (db *DB) RenewInvitation(ctx context.Context, inv iam.Invitation) error {
	oid, err := orgID32(inv.OrgID)
	if err != nil {
		return err
	}
	n, err := db.q.RenewInvitation(ctx, pgdb.RenewInvitationParams{OrgID: oid, ID: inv.ID, TokenHash: inv.TokenHash,
		ExpiresAt: inv.ExpiresAt, Delivery: inv.Delivery, InvitedBy: nullID(inv.InvitedBy)})
	return one("renew invitation", n, err)
}

func (db *DB) CreateServiceAccount(ctx context.Context, sa iam.ServiceAccount) (iam.ServiceAccount, error) {
	oid, err := orgID32(sa.OrgID)
	if err != nil {
		return iam.ServiceAccount{}, err
	}
	r, err := db.q.CreateServiceAccount(ctx, pgdb.CreateServiceAccountParams{
		OrgID: oid, Name: sa.Name, Description: sa.Description, Kind: sa.Kind, Role: string(sa.Role),
		VisitorData: sa.VisitorData, ExpiresAt: sa.ExpiresAt, CreatedBy: nullID(sa.CreatedBy),
		AgentGroup: sa.Group, SupervisorUserID: nullID(sa.SupervisorUserID), AllowedCidrs: sa.AllowedCIDRs,
	})
	if err != nil {
		return iam.ServiceAccount{}, iamErr("create service account", err)
	}
	sa.ID, sa.CreatedAt = r.ID, r.CreatedAt
	return sa, nil
}

// EnsureIngestServiceAccount implements iam.Store: under a per-org advisory lock (the unique index of 00120 backs it).
func (db *DB) EnsureIngestServiceAccount(ctx context.Context, sa iam.ServiceAccount, siteID uint32) (iam.ServiceAccount, bool, error) {
	oid, err := orgID32(sa.OrgID)
	if err != nil {
		return iam.ServiceAccount{}, false, err
	}
	sid, err := orgID32(siteID)
	if err != nil {
		return iam.ServiceAccount{}, false, err
	}
	var id int64
	created := false
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if err := q.LockIngestServiceAccount(ctx, oid); err != nil {
			return iamErr("lock ingest service account", err)
		}
		id, err = q.IngestServiceAccountID(ctx, oid)
		if errors.Is(err, pgx.ErrNoRows) {
			id, err = q.CreateIngestServiceAccount(ctx, pgdb.CreateIngestServiceAccountParams{OrgID: oid, Name: sa.Name,
				Description: sa.Description, Role: string(sa.Role), CreatedBy: nullID(sa.CreatedBy)})
			created = err == nil
		}
		if err != nil {
			return iamErr("ingest service account", err)
		}
		if err := q.UpsertServiceAccountSiteGrant(ctx, pgdb.UpsertServiceAccountSiteGrantParams{OrgID: oid, SiteID: sid,
			ServiceAccountID: nullID(id), Role: string(authz.SiteRoleAdmin), CreatedBy: nullID(sa.CreatedBy)}); err != nil {
			return iamErr("grant ingest service account", err)
		}
		return nil
	})
	if err != nil {
		return iam.ServiceAccount{}, false, err
	}
	out, err := db.ServiceAccountByID(ctx, sa.OrgID, id)
	return out, created, err
}

func (db *DB) ServiceAccountByID(ctx context.Context, orgID uint32, id int64) (iam.ServiceAccount, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return iam.ServiceAccount{}, err
	}
	r, err := db.q.ServiceAccountByID(ctx, pgdb.ServiceAccountByIDParams{OrgID: oid, ID: id})
	if err != nil {
		return iam.ServiceAccount{}, iamErr("service account", err)
	}
	return iam.ServiceAccount{
		ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Description: r.Description, Kind: r.Kind, Role: authz.OrgRole(r.Role),
		VisitorData: r.VisitorData, ExpiresAt: r.ExpiresAt, DisabledAt: r.DisabledAt, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
		Group: r.AgentGroup, SupervisorUserID: r.SupervisorUserID, AllowedCIDRs: prefixes(r.AllowedCidrs),
		WriteWithoutConfirmation: r.WriteWithoutConfirmation,
	}, nil
}

// prefixes parses cidr[] read as text[]; nil stays nil (no network restriction).
func prefixes(ss []string) []netip.Prefix {
	if ss == nil {
		return nil
	}
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func perms(ss []string) []authz.Permission {
	if ss == nil {
		return nil
	}
	out := make([]authz.Permission, len(ss))
	for i, s := range ss {
		out[i] = authz.Permission(s)
	}
	return out
}

func strs(ps []authz.Permission) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

func (db *DB) CreateToken(ctx context.Context, t iam.Token) (iam.Token, error) {
	oid, err := orgID32(t.OrgID)
	if err != nil {
		return iam.Token{}, err
	}
	var siteIDs []int32
	for _, id := range t.SiteIDs {
		sid, err := orgID32(id)
		if err != nil {
			return iam.Token{}, err
		}
		siteIDs = append(siteIDs, sid)
	}
	r, err := db.q.CreateToken(ctx, pgdb.CreateTokenParams{
		OrgID: oid, Name: t.Name, TokenHash: t.Hash, Kind: t.Kind, ScopesV2: strs(t.Scopes), Last4: t.Last4,
		UserID: nullID(t.UserID), ServiceAccountID: nullID(t.ServiceAccountID), SiteIds: siteIDs, CreatedBy: nullID(t.CreatedBy),
		ExpiresAt: t.ExpiresAt, Restrictions: restrictionsJSON(t.Restrictions), OauthClientID: nullText(t.OAuthClientID), ClientJwks: t.ClientJWKS,
	})
	if err != nil {
		return iam.Token{}, iamErr("create token", err)
	}
	t.ID, t.CreatedAt = r.ID, r.CreatedAt
	return t, nil
}

// TokenByHash resolves the token's org through a pre-org function (migration 00044), then reads the token scoped
// to that org.
func (db *DB) TokenByHash(ctx context.Context, hash string) (iam.Token, error) {
	org, err := db.q.TokenOrg(ctx, hash)
	if err == nil && org == 0 {
		return iam.Token{}, iam.ErrNotFound
	}
	if err != nil {
		return iam.Token{}, iamErr("token org", err)
	}
	r, err := db.q.TokenByHash(authz.WithTenant(ctx, uint32(org)), hash)
	if err != nil {
		return iam.Token{}, iamErr("token by hash", err)
	}
	var siteIDs []uint32
	if r.SiteIds != nil {
		siteIDs = make([]uint32, len(r.SiteIds))
		for i, id := range r.SiteIds {
			siteIDs[i] = uint32(id)
		}
	}
	t := iam.Token{
		ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Kind: r.Kind, UserID: r.UserID, ServiceAccountID: r.ServiceAccountID,
		Hash: r.TokenHash, LegacyScopes: r.Scopes, Scopes: perms(r.ScopesV2), SiteIDs: siteIDs, Last4: r.Last4,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt, RevokedAt: r.RevokedAt,
		OwnerActive: r.OwnerActive, OwnerHasMFA: r.OwnerHasMfa, AllowedCIDRs: prefixes(r.AllowedCidrs),
		Restrictions: restrictionsOf(r.Restrictions), Agent: r.Agent, AgentGroup: r.AgentGroup, SupervisorUserID: r.SupervisorUserID,
		SupervisorActive: r.SupervisorActive, WriteWithoutConfirmation: r.WriteWithoutConfirmation,
		OAuthClientID: r.OauthClientID, ClientJWKS: r.ClientJwks,
	}
	if r.SupervisorRole.Valid {
		t.Supervisor = &authz.Membership{Role: authz.OrgRole(r.SupervisorRole.String), VisitorData: r.SupervisorVisitorData}
	}
	return t, nil
}

// TokenByID reads a token of org by id like TokenByHash (an approved MCP change loads its requester's rights).
func (db *DB) TokenByID(ctx context.Context, orgID uint32, id int64) (iam.Token, error) {
	hash, err := db.q.TokenHashByID(authz.WithTenant(ctx, orgID), id)
	if err != nil {
		return iam.Token{}, iamErr("token hash", err)
	}
	return db.TokenByHash(ctx, hash)
}

// TokenByClientID resolves an agent's OAuth client to its org through a pre-org function (migration 00119), then reads
// it like TokenByHash.
func (db *DB) TokenByClientID(ctx context.Context, clientID string) (iam.Token, error) {
	org, err := db.q.TokenClientOrg(ctx, clientID)
	if err == nil && org == 0 {
		return iam.Token{}, iam.ErrNotFound
	}
	if err != nil {
		return iam.Token{}, iamErr("token client org", err)
	}
	hash, err := db.q.TokenHashByClientID(authz.WithTenant(ctx, uint32(org)), clientID)
	if err != nil {
		return iam.Token{}, iamErr("token by client id", err)
	}
	return db.TokenByHash(ctx, hash)
}

func (db *DB) RotateClientCredential(ctx context.Context, orgID uint32, id int64, hash string, jwks []byte) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.RotateClientCredential(ctx, pgdb.RotateClientCredentialParams{TokenHash: hash, ClientJwks: jwks, OrgID: oid, ID: id})
	return one("rotate client credential", n, err)
}

func (db *DB) SetWriteWithoutConfirmation(ctx context.Context, orgID uint32, saID int64, enabled bool) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.SetWriteWithoutConfirmation(ctx, pgdb.SetWriteWithoutConfirmationParams{Enabled: enabled, OrgID: oid, ID: saID})
	if err == nil && n == 0 {
		return iam.ErrNotFound
	}
	return iamErr("set write without confirmation", err)
}

func (db *DB) RevokeAgentTokens(ctx context.Context, orgID uint32) (int64, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return 0, err
	}
	n, err := db.q.RevokeAgentTokens(ctx, oid)
	return n, iamErr("revoke agent tokens", err)
}

func (db *DB) RevokeToken(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.RevokeToken(ctx, pgdb.RevokeTokenParams{OrgID: oid, ID: id})
	return one("revoke token", n, err)
}

func (db *DB) UnownedTokens(ctx context.Context) ([]iam.Token, error) {
	rows, err := db.q.UnownedTokens(ctx)
	if err != nil {
		return nil, iamErr("unowned tokens", err)
	}
	out := make([]iam.Token, len(rows))
	for i, r := range rows {
		out[i] = iam.Token{ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Kind: iam.TokenKindService, LegacyScopes: r.Scopes}
	}
	return out, nil
}

// AssignLegacyServiceAccount creates the legacy service account and attaches the token to it in one transaction.
// A token that got an owner in the meantime (concurrent migration) is left alone and the account is rolled back.
func (db *DB) AssignLegacyServiceAccount(ctx context.Context, t iam.Token, saName string, scopes []authz.Permission) error {
	oid, err := orgID32(t.OrgID)
	if err != nil {
		return err
	}
	errDone := errors.New("already migrated")
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		saID, err := q.CreateLegacyServiceAccount(ctx, pgdb.CreateLegacyServiceAccountParams{OrgID: oid, Name: saName})
		if err != nil {
			return iamErr("create legacy service account", err)
		}
		n, err := q.AssignTokenOwner(ctx, pgdb.AssignTokenOwnerParams{ID: t.ID, ServiceAccountID: nullID(saID), ScopesV2: strs(scopes)})
		if err != nil {
			return iamErr("assign token owner", err)
		}
		if n == 0 {
			return errDone
		}
		return nil
	})
	if errors.Is(err, errDone) {
		return nil
	}
	return err
}

// EnsureTokenOwnerConstraint adds api_tokens_owner_chk (§4.9) once every token has an owner. Idempotent.
func (db *DB) EnsureTokenOwnerConstraint(ctx context.Context) error {
	_, err := db.Pool.Exec(ctx, `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'api_tokens_owner_chk') THEN
        ALTER TABLE api_tokens ADD CONSTRAINT api_tokens_owner_chk CHECK (
            (kind = 'personal' AND user_id IS NOT NULL AND service_account_id IS NULL) OR
            (kind = 'service'  AND service_account_id IS NOT NULL AND user_id IS NULL));
    END IF;
END $$`)
	return iamErr("add api_tokens_owner_chk", err)
}

// EnsureAuditPartitions creates the audit_events partitions for the current and the next two months (§4.8).
// Call on server start and once per day; idempotent and serialised by an advisory lock in the function.
func (db *DB) EnsureAuditPartitions(ctx context.Context) error {
	_, err := db.Pool.Exec(ctx, `SELECT audit_ensure_partitions(2)`)
	return iamErr("audit partitions", err)
}
