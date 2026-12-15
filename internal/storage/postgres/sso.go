package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sso"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// Single sign-on store (internal/sso, migration 00030).

var _ sso.Store = (*DB)(nil)

func ssoConnection(r pgdb.SsoConnection) (sso.Connection, error) {
	c := sso.Connection{ID: r.ID, OrgID: uint32(r.OrgID), Type: r.Type, Issuer: r.Issuer, ClientID: r.ClientID, SecretEnc: r.SecretEnc,
		AllowedDomains: r.AllowedDomains, JITEnabled: r.JitEnabled, DefaultRole: authz.OrgRole(r.DefaultRole),
		GroupsClaim: r.GroupsClaim, Enabled: r.Enabled, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		SAMLMetadataURL: r.SamlMetadataUrl, SAMLMetadata: r.SamlMetadata, SAMLMetadataAt: r.SamlMetadataAt,
		EmailAttribute: r.SamlEmailAttribute, SignRequests: r.SamlSignRequests, SPKeyEnc: r.SamlSpKeyEnc, SPCert: r.SamlSpCert,
		MFATrust: r.MfaTrust, MFAValues: r.MfaValues, IDJAG: r.IDJagEnabled}
	if c.AllowedDomains == nil {
		c.AllowedDomains = []string{}
	}
	if c.MFAValues == nil {
		c.MFAValues = []string{}
	}
	if c.AllowedDomains == nil {
		c.AllowedDomains = []string{}
	}
	if err := json.Unmarshal(r.RoleMapping, &c.RoleMapping); err != nil {
		return c, fmt.Errorf("sso role mapping: %w", err)
	}
	return c, nil
}

// SSOConnection reads an org's connection in that org's scope: sign-in looks it up before anyone is authenticated
// (the org comes from a verified email domain or the connection id in the state).
func (db *DB) SSOConnection(ctx context.Context, orgID uint32) (sso.Connection, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return sso.Connection{}, err
	}
	r, err := db.q.SSOConnection(authz.WithTenant(ctx, orgID), oid)
	if err != nil {
		return sso.Connection{}, iamErr("sso connection", err)
	}
	return ssoConnection(r)
}

// SSOConnectionByID resolves the connection's org through a pre-org function (migration 00044), then reads it there.
func (db *DB) SSOConnectionByID(ctx context.Context, id int64) (sso.Connection, error) {
	org, err := db.q.SSOConnectionOrg(ctx, id)
	if err == nil && org == 0 {
		return sso.Connection{}, iam.ErrNotFound
	}
	if err != nil {
		return sso.Connection{}, iamErr("sso connection org", err)
	}
	r, err := db.q.SSOConnectionByID(authz.WithTenant(ctx, uint32(org)), id)
	if err != nil {
		return sso.Connection{}, iamErr("sso connection", err)
	}
	return ssoConnection(r)
}

func (db *DB) SaveSSOConnection(ctx context.Context, c sso.Connection, enforced bool, by int64) (sso.Connection, error) {
	oid, err := orgID32(c.OrgID)
	if err != nil {
		return c, err
	}
	if c.Type == "" {
		c.Type = sso.TypeOIDC
	}
	if c.MFATrust == "" {
		c.MFATrust = sso.MFAEvidence
	}
	if c.MFAValues == nil {
		c.MFAValues = []string{}
	}
	if c.AllowedDomains == nil {
		c.AllowedDomains = []string{}
	}
	if c.RoleMapping == nil {
		c.RoleMapping = []sso.RoleMap{}
	}
	mapping, err := json.Marshal(c.RoleMapping)
	if err != nil {
		return c, err
	}
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if c.ID, err = q.UpsertSSOConnection(ctx, pgdb.UpsertSSOConnectionParams{OrgID: oid, Issuer: c.Issuer, ClientID: c.ClientID,
			SecretEnc: c.SecretEnc, AllowedDomains: c.AllowedDomains, JitEnabled: c.JITEnabled, DefaultRole: string(c.DefaultRole),
			GroupsClaim: c.GroupsClaim, RoleMapping: mapping, Enabled: c.Enabled, CreatedBy: nullID(by), Type: c.Type,
			SamlMetadataUrl: c.SAMLMetadataURL, SamlMetadata: c.SAMLMetadata, SamlMetadataAt: c.SAMLMetadataAt,
			SamlEmailAttribute: c.EmailAttribute, SamlSignRequests: c.SignRequests, SamlSpKeyEnc: c.SPKeyEnc, SamlSpCert: c.SPCert,
			MfaTrust: c.MFATrust, MfaValues: c.MFAValues, IDJagEnabled: c.IDJAG}); err != nil {
			return err
		}
		return q.SetSSOEnforced(ctx, pgdb.SetSSOEnforcedParams{OrgID: oid, SsoEnforced: enforced, UpdatedBy: nullID(by)})
	})
	return c, iamErr("save sso connection", err)
}

func (db *DB) DeleteSSOConnection(ctx context.Context, orgID uint32) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	return iamErr("delete sso connection", pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.DeleteSSOConnection(ctx, oid)
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		return q.SetSSOEnforced(ctx, pgdb.SetSSOEnforcedParams{OrgID: oid, SsoEnforced: false})
	}))
}

func (db *DB) SSOEnforced(ctx context.Context, orgID uint32) (bool, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return false, err
	}
	v, err := db.q.SSOEnforced(ctx, oid)
	return v, iamErr("sso enforced", err)
}

func (db *DB) VerifiedDomainOrg(ctx context.Context, domain string) (uint32, error) {
	id, err := db.q.VerifiedDomainOrg(ctx, domain) // which org holds it, whichever is asking (pre-org function)
	return uint32(id), iamErr("verified domain", err)
}

func (db *DB) OrgDomains(ctx context.Context, orgID uint32) ([]sso.Domain, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.OrgDomains(ctx, oid)
	if err != nil {
		return nil, iamErr("org domains", err)
	}
	out := make([]sso.Domain, len(rows))
	for i, r := range rows {
		out[i] = sso.Domain{Domain: r.Domain, Token: r.VerificationToken, VerifiedAt: r.VerifiedAt, CreatedAt: r.CreatedAt}
	}
	return out, nil
}

func (db *DB) AddOrgDomain(ctx context.Context, orgID uint32, domain, token string) (sso.Domain, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return sso.Domain{}, err
	}
	r, err := db.q.AddOrgDomain(ctx, pgdb.AddOrgDomainParams{OrgID: oid, Domain: domain, VerificationToken: token})
	if err != nil {
		return sso.Domain{}, iamErr("add domain", err)
	}
	return sso.Domain{Domain: r.Domain, Token: r.VerificationToken, VerifiedAt: r.VerifiedAt, CreatedAt: r.CreatedAt}, nil
}

// VerifyOrgDomain: a domain verified by another org trips org_domains_verified_key (23505 → iam.ErrConflict).
func (db *DB) VerifyOrgDomain(ctx context.Context, orgID uint32, domain string) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.VerifyOrgDomain(ctx, pgdb.VerifyOrgDomainParams{OrgID: oid, Domain: domain})
	if err == nil && n == 0 {
		return iam.ErrNotFound
	}
	return iamErr("verify domain", err)
}

func (db *DB) DeleteOrgDomain(ctx context.Context, orgID uint32, domain string) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteOrgDomain(ctx, pgdb.DeleteOrgDomainParams{OrgID: oid, Domain: domain})
	if err == nil && n == 0 {
		return iam.ErrNotFound
	}
	return iamErr("delete domain", err)
}

// IDJAGConnections lists the enabled OIDC connections of any org that accept ID-JAGs from issuer (migration 00118),
// each read in its org's scope.
func (db *DB) IDJAGConnections(ctx context.Context, issuer string) ([]sso.Connection, error) {
	ids, err := db.q.IDJAGConnections(ctx, issuer)
	if err != nil {
		return nil, iamErr("id-jag connections", err)
	}
	out := make([]sso.Connection, 0, len(ids))
	for _, id := range ids {
		c, err := db.SSOConnectionByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (db *DB) IdentityUser(ctx context.Context, connectionID int64, subject string) (int64, error) {
	id, err := db.q.IdentityUser(ctx, pgdb.IdentityUserParams{ConnectionID: connectionID, Subject: subject})
	return id, iamErr("identity", err)
}

func (db *DB) RecordSSOLogin(ctx context.Context, w sso.LoginWrite) (authz.OrgRole, bool, error) {
	oid, err := orgID32(w.OrgID)
	if err != nil {
		return "", false, err
	}
	var (
		role   authz.OrgRole
		joined bool
	)
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if err := q.LinkIdentity(ctx, pgdb.LinkIdentityParams{ConnectionID: w.ConnectionID, Subject: w.Subject, UserID: w.UserID}); err != nil {
			return err
		}
		if w.JoinRole != "" {
			tag, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
				oid, w.UserID, string(w.JoinRole))
			if err != nil {
				return err
			}
			joined = tag.RowsAffected() == 1
		}
		if w.SetRole != "" && !joined {
			if err := q.SetMembershipRole(ctx, pgdb.SetMembershipRoleParams{OrgID: oid, UserID: w.UserID, Role: string(w.SetRole)}); err != nil {
				return err
			}
		}
		m, err := q.Membership(ctx, pgdb.MembershipParams{OrgID: oid, UserID: w.UserID})
		role = authz.OrgRole(m.Role)
		return err
	})
	return role, joined, iamErr("record sso login", err)
}

func (db *DB) BreakGlassOwners(ctx context.Context, orgID uint32) (int, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return 0, err
	}
	n, err := db.q.BreakGlassOwners(ctx, oid)
	return int(n), iamErr("break-glass owners", err)
}

// ssoPolicies marks the orgs that require SSO from userID (UserGrants).
func (db *DB) ssoPolicies(ctx context.Context, userID int64, pols map[uint32]authz.OrgPolicy) error {
	rows, err := db.q.SSOUserPolicies(ctx, userID)
	if err != nil {
		return iamErr("sso policies", err)
	}
	for _, r := range rows {
		p := pols[uint32(r.OrgID)]
		p.SSORequired, p.SSOTokenReauthDays, p.SSOLastLogin = true, int(r.SsoTokenReauthDays), r.LastLoginAt
		pols[uint32(r.OrgID)] = p
	}
	return nil
}

func (db *DB) AnySSOEnabled(ctx context.Context) (bool, error) {
	ok, err := db.q.AnySSOEnabled(ctx)
	return ok, iamErr("any sso", err)
}

func (db *DB) UpdateSAMLMetadata(ctx context.Context, connectionID int64, metadata string) error {
	return iamErr("update saml metadata", db.q.UpdateSAMLMetadata(ctx, pgdb.UpdateSAMLMetadataParams{ID: connectionID, SamlMetadata: metadata}))
}

func (db *DB) ConsumeSAMLAssertion(ctx context.Context, connectionID int64, assertionID string, expiresAt time.Time) (bool, error) {
	n, err := db.q.ConsumeSAMLAssertion(ctx, pgdb.ConsumeSAMLAssertionParams{ConnectionID: connectionID, AssertionID: assertionID, ExpiresAt: expiresAt})
	return n == 1, iamErr("consume saml assertion", err)
}
