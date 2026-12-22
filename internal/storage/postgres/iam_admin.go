package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// IAM store methods of the HTTP layer (6b): setup, links, account and org administration.

func (db *DB) CountOrgs(ctx context.Context) (int64, error) {
	n, err := db.q.CountOrgs(ctx)
	return n, iamErr("count orgs", err)
}

func (db *DB) CountUsers(ctx context.Context) (int64, error) {
	n, err := db.q.CountUsers(ctx)
	return n, iamErr("count users", err)
}

// Bootstrap creates the first user in one transaction, serialised by an advisory lock so two pods (or the env
// bootstrap and the setup wizard) cannot both create a first admin.
func (db *DB) Bootstrap(ctx context.Context, b iam.BootstrapRows) (iam.BootstrapResult, error) {
	var res iam.BootstrapResult
	err := pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('adnek_bootstrap'))`); err != nil {
			return iamErr("bootstrap lock", err)
		}
		// Instance setup: the first user becomes owner of every org (guarded by "no user yet" under the lock).
		if err := scopeTx(ctx, tx, "*"); err != nil {
			return err
		}
		q := db.q.WithTx(tx)
		n, err := q.CountUsers(ctx)
		if err != nil {
			return iamErr("count users", err)
		}
		if n > 0 {
			return fmt.Errorf("bootstrap: a user exists: %w", iam.ErrConflict)
		}
		u := b.User
		r, err := q.CreateUser(ctx, pgdb.CreateUserParams{
			Email: u.Email, EmailVerifiedAt: u.EmailVerifiedAt, Name: u.Name, PasswordHash: nullText(u.PasswordHash),
			Status: u.Status, Locale: u.Locale,
		})
		if err != nil {
			return iamErr("create user", err)
		}
		u.ID, u.CreatedAt = r.ID, r.CreatedAt
		if err := q.SetInstanceAdmin(ctx, u.ID); err != nil {
			return iamErr("instance admin", err)
		}
		ids, err := q.OrgIDs(ctx)
		if err != nil {
			return iamErr("org ids", err)
		}
		if len(ids) == 0 {
			o, err := q.CreateOrg(ctx, b.OrgName)
			if err != nil {
				return iamErr("create org", err)
			}
			ids, res.CreatedOrg = []int32{o.ID}, true
			if s := b.Site; s != nil {
				var feats []string // nil: a website with the blog preset's features (CreateSite)
				if s.Features != "" {
					feats = s.FeatureList()
				}
				sr, err := q.CreateSite(ctx, pgdb.CreateSiteParams{OrgID: o.ID, Name: s.Name, Domain: s.Domain, Timezone: s.Timezone, Currency: s.Currency,
					Kind: s.Kind, Features: feats})
				if err != nil {
					return iamErr("create site", err)
				}
				res.SiteID = uint32(sr.ID)
			}
		}
		for _, id := range ids {
			if err := q.AddMembership(ctx, pgdb.AddMembershipParams{OrgID: id, UserID: u.ID, Role: string(authz.RoleOwner)}); err != nil {
				return iamErr("add owner", err)
			}
			res.OrgIDs = append(res.OrgIDs, uint32(id))
		}
		res.User = u
		return nil
	})
	return res, err
}

func (db *DB) CreateLink(ctx context.Context, hash []byte, purpose string, userID int64, expiresAt time.Time) error {
	return iamErr("create link", db.q.CreateLink(ctx, pgdb.CreateLinkParams{TokenHash: hash, Purpose: purpose, ExpiresAt: expiresAt, UserID: nullID(userID)}))
}

func (db *DB) UseLink(ctx context.Context, hash []byte, purposes ...string) (string, int64, error) {
	r, err := db.q.UseLink(ctx, pgdb.UseLinkParams{TokenHash: hash, Purposes: purposes})
	if err != nil {
		return "", 0, iamErr("use link", err)
	}
	return r.Purpose, r.UserID, nil
}

func (db *DB) UpdateUserProfile(ctx context.Context, userID int64, name, locale string) error {
	n, err := db.q.UpdateUserProfile(ctx, pgdb.UpdateUserProfileParams{ID: userID, Name: name, Locale: locale})
	return one("update profile", n, err)
}

func (db *DB) DeletePasskey(ctx context.Context, userID, id int64) error {
	n, err := db.q.DeletePasskey(ctx, pgdb.DeletePasskeyParams{UserID: userID, ID: id})
	return one("delete passkey", n, err)
}

// RenamePasskey sets the display name of one of the user's passkeys (ErrNotFound otherwise).
func (db *DB) RenamePasskey(ctx context.Context, userID, id int64, name string) error {
	n, err := db.q.RenamePasskey(ctx, pgdb.RenamePasskeyParams{UserID: userID, ID: id, Name: name})
	return one("rename passkey", n, err)
}

// CountRecoveryCodes returns how many of the user's recovery codes are still unused.
func (db *DB) CountRecoveryCodes(ctx context.Context, userID int64) (int, error) {
	n, err := db.q.CountRecoveryCodes(ctx, userID)
	return int(n), iamErr("count recovery codes", err)
}

// SetUserStatus sets users.status (active | disabled).
func (db *DB) SetUserStatus(ctx context.Context, userID int64, status string) error {
	n, err := db.q.SetUserStatus(ctx, pgdb.SetUserStatusParams{ID: userID, Status: status})
	return one("set user status", n, err)
}

func (db *DB) ListSessions(ctx context.Context, userID int64) ([]iam.Session, error) {
	rows, err := db.q.ListSessions(ctx, userID)
	if err != nil {
		return nil, iamErr("list sessions", err)
	}
	out := make([]iam.Session, len(rows))
	for i, r := range rows {
		out[i] = iam.Session{
			ID: r.ID, UserID: userID, AuthMethod: r.AuthMethod, AAL: uint8(r.Aal), AuthTime: r.AuthTime, CreatedAt: r.CreatedAt,
			LastSeenAt: r.LastSeenAt, ExpiresAt: r.ExpiresAt, IPPrefix: r.IpPrefix, UserAgent: r.UserAgent, IDPMFA: r.IdpMfa,
		}
	}
	return out, nil
}

func (db *DB) RevokeUserSession(ctx context.Context, userID, id int64) error {
	n, err := db.q.RevokeUserSession(ctx, pgdb.RevokeUserSessionParams{UserID: userID, ID: id})
	return one("revoke session", n, err)
}

func uint32s(ids []int32) []uint32 {
	if ids == nil {
		return nil
	}
	out := make([]uint32, len(ids))
	for i, id := range ids {
		out[i] = uint32(id)
	}
	return out
}

func (db *DB) ListTokens(ctx context.Context, f iam.TokenFilter) ([]iam.Token, error) {
	p := pgdb.ListTokensParams{UserID: nullID(f.UserID), ServiceAccountID: nullID(f.ServiceAccountID)}
	if f.OrgID != 0 {
		oid, err := orgID32(f.OrgID)
		if err != nil {
			return nil, nil
		}
		p.OrgID = pgtype.Int4{Int32: oid, Valid: true}
	}
	if f.OrgID == 0 && f.UserID != 0 {
		ctx = ownCredentials(ctx) // the user's tokens in all their orgs (/me)
	}
	rows, err := db.q.ListTokens(ctx, p)
	if err != nil {
		return nil, iamErr("list tokens", err)
	}
	out := make([]iam.Token, len(rows))
	for i, r := range rows {
		out[i] = iam.Token{
			ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Kind: r.Kind, UserID: r.UserID, ServiceAccountID: r.ServiceAccountID,
			LegacyScopes: r.Scopes, Scopes: perms(r.ScopesV2), SiteIDs: uint32s(r.SiteIds), Last4: r.Last4, CreatedBy: r.CreatedBy,
			CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt,
			Restrictions: restrictionsOf(r.Restrictions), OAuthClientID: r.OauthClientID, ClientJWKS: r.ClientJwks,
		}
	}
	return out, nil
}

func (db *DB) RevokePersonalToken(ctx context.Context, userID, id int64) error {
	ctx = ownCredentials(ctx)
	n, err := db.q.RevokePersonalToken(ctx, pgdb.RevokePersonalTokenParams{UserID: nullID(userID), ID: id})
	return one("revoke token", n, err)
}

func (db *DB) RevokeRecentCredentials(ctx context.Context, userID int64, since time.Time) error {
	ctx = ownCredentials(ctx)
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if err := q.RevokePersonalTokensSince(ctx, pgdb.RevokePersonalTokensSinceParams{UserID: nullID(userID), Since: since}); err != nil {
			return iamErr("revoke recent tokens", err)
		}
		return iamErr("revoke recent oauth grants", q.RevokeOAuthGrantsSince(ctx, pgdb.RevokeOAuthGrantsSinceParams{UserID: userID, Since: since}))
	})
}

func (db *DB) ListMembers(ctx context.Context, orgID uint32) ([]iam.Member, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListMembers(ctx, oid)
	if err != nil {
		return nil, iamErr("list members", err)
	}
	grants, err := db.q.OrgUserSiteGrants(ctx, oid)
	if err != nil {
		return nil, iamErr("org site grants", err)
	}
	byUser := map[int64][]iam.InvitedSiteGrant{}
	for _, g := range grants {
		byUser[g.UserID.Int64] = append(byUser[g.UserID.Int64], iam.InvitedSiteGrant{SiteID: uint32(g.SiteID), Role: authz.SiteRole(g.Role), VisitorData: g.VisitorData})
	}
	out := make([]iam.Member, len(rows))
	for i, r := range rows {
		out[i] = iam.Member{
			User: iam.User{ID: r.ID, Email: r.Email, Name: r.Name, EmailVerifiedAt: r.EmailVerifiedAt, LastLoginAt: r.LastLoginAt, Status: r.Status,
				Locale: r.Locale},
			HasMFA: r.HasMfa, Role: authz.OrgRole(r.Role), VisitorData: r.VisitorData, SiteGrants: byUser[r.ID], CreatedAt: r.CreatedAt,
		}
	}
	return out, nil
}

func (db *DB) UpdateMembership(ctx context.Context, orgID uint32, userID int64, m authz.Membership) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.UpdateMembership(ctx, pgdb.UpdateMembershipParams{OrgID: oid, UserID: userID, Role: string(m.Role), VisitorData: m.VisitorData})
	return one("update membership", n, err)
}

func roleStrings(rs []authz.OrgRole) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	return out
}

func (db *DB) RevokeInvitationsBy(ctx context.Context, orgID uint32, inviterID int64, roles []authz.OrgRole) (int64, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return 0, err
	}
	n, err := db.q.RevokeInvitationsBy(ctx, pgdb.RevokeInvitationsByParams{OrgID: oid, InvitedBy: nullID(inviterID), Roles: roleStrings(roles)})
	return n, iamErr("revoke invitations", err)
}

func (db *DB) RemoveMember(ctx context.Context, orgID uint32, userID, reassignTo int64) (iam.RemovalResult, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return iam.RemovalResult{}, err
	}
	var res iam.RemovalResult
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		var err error
		if res.TokensRevoked, err = q.RevokeMemberTokens(ctx, pgdb.RevokeMemberTokensParams{OrgID: oid, UserID: nullID(userID)}); err != nil {
			return iamErr("revoke member tokens", err)
		}
		if res.InvitationsRevoked, err = q.RevokeInvitationsBy(ctx, pgdb.RevokeInvitationsByParams{
			OrgID: oid, InvitedBy: nullID(userID), Roles: roleStrings(authz.OrgRoles),
		}); err != nil {
			return iamErr("revoke member invitations", err)
		}
		if reassignTo == 0 {
			res.ServiceAccounts, err = q.DisableCreatedServiceAccounts(ctx, pgdb.DisableCreatedServiceAccountsParams{OrgID: oid, CreatedBy: nullID(userID)})
		} else {
			res.ServiceAccounts, err = q.ReassignCreatedServiceAccounts(ctx, pgdb.ReassignCreatedServiceAccountsParams{
				NewOwner: nullID(reassignTo), OrgID: oid, UserID: nullID(userID),
			})
		}
		if err != nil {
			return iamErr("member service accounts", err)
		}
		n, err := q.DeleteMembership(ctx, pgdb.DeleteMembershipParams{OrgID: oid, UserID: userID})
		return one("delete membership", n, err)
	})
	return res, err // the deferred last-owner trigger fires at commit: ErrLastOwner via iamErr
}

func (db *DB) CreatedServiceAccounts(ctx context.Context, orgID uint32, userID int64) ([]iam.ServiceAccount, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.CreatedServiceAccounts(ctx, pgdb.CreatedServiceAccountsParams{OrgID: oid, CreatedBy: nullID(userID)})
	if err != nil {
		return nil, iamErr("created service accounts", err)
	}
	out := make([]iam.ServiceAccount, len(rows))
	for i, r := range rows {
		out[i] = iam.ServiceAccount{ID: r.ID, OrgID: orgID, Role: authz.OrgRole(r.Role)}
	}
	return out, nil
}

func (db *DB) UpsertSiteGrant(ctx context.Context, orgID, siteID uint32, userID int64, g authz.SiteGrant, createdBy int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	sid, err := orgID32(siteID)
	if err != nil {
		return err
	}
	return iamErr("site grant", db.q.UpsertUserSiteGrant(ctx, pgdb.UpsertUserSiteGrantParams{
		OrgID: oid, SiteID: sid, UserID: nullID(userID), Role: string(g.Role), VisitorData: g.VisitorData, CreatedBy: nullID(createdBy),
	}))
}

func (db *DB) DeleteSiteGrant(ctx context.Context, orgID, siteID uint32, userID int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	sid, err := orgID32(siteID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteUserSiteGrant(ctx, pgdb.DeleteUserSiteGrantParams{OrgID: oid, SiteID: sid, UserID: nullID(userID)})
	return one("delete site grant", n, err)
}

func (db *DB) ListInvitations(ctx context.Context, orgID uint32) ([]iam.Invitation, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListInvitations(ctx, oid)
	if err != nil {
		return nil, iamErr("list invitations", err)
	}
	out := make([]iam.Invitation, len(rows))
	for i, r := range rows {
		out[i] = iam.Invitation{
			ID: r.ID, OrgID: uint32(r.OrgID), Email: r.Email, Role: authz.OrgRole(r.Role), VisitorData: r.VisitorData,
			Delivery: r.Delivery, InvitedBy: r.InvitedBy, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
		}
		if err := json.Unmarshal(r.SiteGrants, &out[i].SiteGrants); err != nil {
			return nil, fmt.Errorf("invitation site grants: %w", err)
		}
	}
	return out, nil
}

func (db *DB) ListServiceAccounts(ctx context.Context, orgID uint32) ([]iam.ServiceAccount, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListServiceAccounts(ctx, oid)
	if err != nil {
		return nil, iamErr("list service accounts", err)
	}
	out := make([]iam.ServiceAccount, len(rows))
	for i, r := range rows {
		out[i] = iam.ServiceAccount{
			ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Description: r.Description, Kind: r.Kind, Role: authz.OrgRole(r.Role),
			VisitorData: r.VisitorData, ExpiresAt: r.ExpiresAt, DisabledAt: r.DisabledAt, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
			Group: r.AgentGroup, SupervisorUserID: r.SupervisorUserID, AllowedCIDRs: prefixes(r.AllowedCidrs),
			WriteWithoutConfirmation: r.WriteWithoutConfirmation,
		}
	}
	return out, nil
}

func (db *DB) UpdateServiceAccount(ctx context.Context, sa iam.ServiceAccount) error {
	oid, err := orgID32(sa.OrgID)
	if err != nil {
		return err
	}
	n, err := db.q.UpdateServiceAccount(ctx, pgdb.UpdateServiceAccountParams{
		OrgID: oid, ID: sa.ID, Name: sa.Name, Description: sa.Description, Role: string(sa.Role), VisitorData: sa.VisitorData,
		DisabledAt: sa.DisabledAt, AgentGroup: sa.Group, SupervisorUserID: nullID(sa.SupervisorUserID), AllowedCidrs: sa.AllowedCIDRs,
	})
	return one("update service account", n, err)
}

func (db *DB) DeleteServiceAccount(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteServiceAccount(ctx, pgdb.DeleteServiceAccountParams{OrgID: oid, ID: id})
	return one("delete service account", n, err)
}

func (db *DB) UpdateOrgPolicy(ctx context.Context, orgID uint32, p authz.OrgPolicy, updatedBy int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.UpdateOrgPolicy(ctx, pgdb.UpdateOrgPolicyParams{
		OrgID: oid, MfaRequired: p.MFARequired, SessionIdleMinutes: int32(p.SessionIdleMinutes), SessionMaxHours: int32(p.SessionMaxHours), //nolint:gosec // bounded by iam
		TokenMaxDays: int32(p.TokenMaxDays), AllowNonExpiringTokens: p.AllowNonExpiringTokens, McpEnabled: p.MCPEnabled, //nolint:gosec // bounded by iam
		McpScopeCeiling: strs(p.MCPScopeCeiling),
		McpDenyClasses:  nonNil(p.MCPDenyClasses),
		UpdatedBy:       nullID(updatedBy),
	})
	return one("update policy", n, err)
}

// SetTokenRestrictions replaces the restrictions of a live token of org orgID (row-level security: that org; the caller
// checked the token is the actor's own or one of a service account it manages).
func (db *DB) SetTokenRestrictions(ctx context.Context, orgID uint32, id int64, r authz.Restrictions) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.SetTokenRestrictions(authz.WithTenant(ctx, orgID), pgdb.SetTokenRestrictionsParams{OrgID: oid, ID: id, Restrictions: restrictionsJSON(r)})
	return one("set token restrictions", n, err)
}

// restrictionsJSON encodes credential restrictions for the restrictions jsonb columns (migration 00108).
func restrictionsJSON(r authz.Restrictions) []byte {
	b, _ := json.Marshal(r) // plain struct, cannot fail
	return b
}

// restrictionsOf decodes a restrictions column (written only by restrictionsJSON).
func restrictionsOf(b []byte) authz.Restrictions {
	var r authz.Restrictions
	_ = json.Unmarshal(b, &r)
	return r
}
