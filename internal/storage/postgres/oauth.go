package postgres

import (
	"cmp"
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// The OAuth store implements oauth.Store (with the iam.Store methods UserByID, UserGrants and SitesByIDs).
// It imports oauth for its row types only. Errors map like iam's: no rows → iam.ErrNotFound.
var _ oauth.Store = (*DB)(nil)

// siteIDs32 keeps nil (= all sites) distinct from an empty list.
func siteIDs32(ids []uint32) []int32 {
	if ids == nil {
		return nil
	}
	out := make([]int32, len(ids))
	for i, id := range ids {
		out[i] = int32(id)
	}
	return out
}

func siteIDsU(ids []int32) []uint32 {
	if ids == nil {
		return nil
	}
	out := make([]uint32, len(ids))
	for i, id := range ids {
		out[i] = uint32(id)
	}
	return out
}

func jsonb(b []byte) []byte {
	if len(b) == 0 {
		return []byte("{}")
	}
	return b
}

func (db *DB) OAuthClient(ctx context.Context, id string) (oauth.Client, error) {
	r, err := db.q.OAuthClientByID(ctx, id)
	if err != nil {
		return oauth.Client{}, iamErr("oauth client", err)
	}
	return oauth.Client{
		ID: r.ClientID, Registration: r.Registration, Name: r.Name, ClientURI: r.ClientUri.String, LogoURI: r.LogoUri.String,
		RedirectURIs: r.RedirectUris, AuthMethod: r.AuthMethod, Metadata: r.Metadata, MetadataExpiresAt: r.MetadataExpiresAt,
		CreatedAt: r.CreatedAt, DisabledAt: r.DisabledAt,
	}, nil
}

func (db *DB) SaveCIMDClient(ctx context.Context, c oauth.Client) error {
	return iamErr("save cimd client", db.q.SaveCIMDClient(ctx, pgdb.SaveCIMDClientParams{
		ClientID: c.ID, Name: c.Name, RedirectUris: c.RedirectURIs, Metadata: jsonb(c.Metadata),
		MetadataExpiresAt: c.MetadataExpiresAt, ClientUri: nullText(c.ClientURI), LogoUri: nullText(c.LogoURI), AuthMethod: cmp.Or(c.AuthMethod, "none"),
	}))
}

func (db *DB) CreateOAuthClient(ctx context.Context, c oauth.Client) error {
	return iamErr("create oauth client", db.q.CreateOAuthClient(ctx, pgdb.CreateOAuthClientParams{
		ClientID: c.ID, Registration: c.Registration, Name: c.Name, RedirectUris: c.RedirectURIs, Metadata: jsonb(c.Metadata),
		ClientUri: nullText(c.ClientURI), LogoUri: nullText(c.LogoURI),
	}))
}

func (db *DB) CreateOAuthCode(ctx context.Context, c oauth.Code) error {
	oid, err := orgID32(c.OrgID)
	if err != nil {
		return err
	}
	return iamErr("create oauth code", db.q.CreateOAuthCode(ctx, pgdb.CreateOAuthCodeParams{
		CodeHash: c.Hash, ClientID: c.ClientID, UserID: c.UserID, OrgID: oid, RedirectUri: c.RedirectURI,
		CodeChallenge: c.CodeChallenge, Resource: c.Resource, Scopes: strs(c.Scopes), SiteIds: siteIDs32(c.SiteIDs),
		RefreshDays: int32(c.RefreshDays), ExpiresAt: c.ExpiresAt, Restrictions: restrictionsJSON(c.Restrictions), AalFromIdp: c.AALFromIdP,
	}))
}

// OAuthCode resolves the code's org through a pre-org function (migration 00047), then reads the code scoped to that
// org.
func (db *DB) OAuthCode(ctx context.Context, hash []byte) (oauth.Code, error) {
	org, err := db.q.OAuthCodeOrg(ctx, hash)
	if err == nil && org == 0 {
		return oauth.Code{}, iam.ErrNotFound
	}
	if err != nil {
		return oauth.Code{}, iamErr("oauth code org", err)
	}
	r, err := db.q.OAuthCodeByHash(authz.WithTenant(ctx, uint32(org)), hash)
	if err != nil {
		return oauth.Code{}, iamErr("oauth code", err)
	}
	return oauth.Code{
		Hash: r.CodeHash, ClientID: r.ClientID, UserID: r.UserID, OrgID: uint32(r.OrgID), RedirectURI: r.RedirectUri,
		CodeChallenge: r.CodeChallenge, Resource: r.Resource, Scopes: perms(r.Scopes), SiteIDs: siteIDsU(r.SiteIds),
		RefreshDays: int(r.RefreshDays), ExpiresAt: r.ExpiresAt, UsedAt: r.UsedAt, GrantID: r.GrantID.Int64,
		Restrictions: restrictionsOf(r.Restrictions), AALFromIdP: r.AalFromIdp,
	}, nil
}

func insertTokens(ctx context.Context, q *pgdb.Queries, grantID int64, ts ...oauth.Token) error {
	for _, t := range ts {
		var sc []string // NULL: the grant's scopes
		if t.Scopes != nil {
			sc = strs(t.Scopes)
		}
		if err := q.InsertOAuthToken(ctx, pgdb.InsertOAuthTokenParams{
			TokenHash: t.Hash, GrantID: grantID, Kind: t.Kind, ExpiresAt: t.ExpiresAt, Scopes: sc,
		}); err != nil {
			return iamErr("insert oauth token", err)
		}
	}
	return nil
}

func (db *DB) RedeemOAuthCode(ctx context.Context, codeHash []byte, g oauth.Grant, access, refresh oauth.Token) (oauth.Grant, error) {
	oid, err := orgID32(g.OrgID)
	if err != nil {
		return oauth.Grant{}, err
	}
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.UseOAuthCode(ctx, codeHash)
		if err != nil {
			return iamErr("use oauth code", err)
		}
		if n == 0 {
			return oauth.ErrUsed
		}
		r, err := q.CreateOAuthGrant(ctx, pgdb.CreateOAuthGrantParams{
			OrgID: oid, UserID: g.UserID, ClientID: g.ClientID, Resource: g.Resource, Scopes: strs(g.Scopes),
			SiteIds: siteIDs32(g.SiteIDs), RefreshDays: int32(g.RefreshDays), ExpiresAt: g.ExpiresAt,
			Restrictions: restrictionsJSON(g.Restrictions), AalFromIdp: g.AALFromIdP,
		})
		if err != nil {
			return iamErr("create oauth grant", err)
		}
		g.ID, g.CreatedAt = r.ID, r.CreatedAt
		if err := q.SetOAuthCodeGrant(ctx, pgdb.SetOAuthCodeGrantParams{CodeHash: codeHash, GrantID: pgtype.Int8{Int64: g.ID, Valid: true}}); err != nil {
			return iamErr("link oauth code", err)
		}
		if err := q.TouchOAuthClient(ctx, g.ClientID); err != nil {
			return iamErr("touch oauth client", err)
		}
		return insertTokens(ctx, q, g.ID, access, refresh)
	})
	if err != nil {
		return oauth.Grant{}, err
	}
	return g, nil
}

// IssueOAuthGrant creates g with its only token, access, in one transaction (identity assertion grants). ErrNotFound
// when the membership is gone.
func (db *DB) IssueOAuthGrant(ctx context.Context, g oauth.Grant, access oauth.Token) (oauth.Grant, error) {
	oid, err := orgID32(g.OrgID)
	if err != nil {
		return oauth.Grant{}, err
	}
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		r, err := q.CreateOAuthGrant(ctx, pgdb.CreateOAuthGrantParams{
			OrgID: oid, UserID: g.UserID, ClientID: g.ClientID, Resource: g.Resource, Scopes: strs(g.Scopes),
			SiteIds: siteIDs32(g.SiteIDs), RefreshDays: int32(g.RefreshDays), ExpiresAt: g.ExpiresAt,
			Restrictions: restrictionsJSON(g.Restrictions), AalFromIdp: g.AALFromIdP,
		})
		if err != nil {
			return iamErr("create oauth grant", err)
		}
		g.ID, g.CreatedAt = r.ID, r.CreatedAt
		if err := q.TouchOAuthClient(ctx, g.ClientID); err != nil {
			return iamErr("touch oauth client", err)
		}
		return insertTokens(ctx, q, g.ID, access)
	})
	return g, err
}

// OAuthToken resolves the token's org through a pre-org function (migration 00046), then reads token and grant scoped
// to that org.
func (db *DB) OAuthToken(ctx context.Context, hash []byte) (oauth.Token, oauth.Grant, error) {
	org, err := db.q.OAuthTokenOrg(ctx, hash)
	if err == nil && org == 0 {
		return oauth.Token{}, oauth.Grant{}, iam.ErrNotFound
	}
	if err != nil {
		return oauth.Token{}, oauth.Grant{}, iamErr("oauth token org", err)
	}
	r, err := db.q.OAuthTokenByHash(authz.WithTenant(ctx, uint32(org)), hash)
	if err != nil {
		return oauth.Token{}, oauth.Grant{}, iamErr("oauth token", err)
	}
	return oauth.Token{Hash: r.TokenHash, GrantID: r.GrantID, Kind: r.Kind, ExpiresAt: r.ExpiresAt, UsedAt: r.UsedAt},
		oauth.Grant{
			ID: r.GrantID, OrgID: uint32(r.OrgID), UserID: r.UserID, ClientID: r.ClientID, Resource: r.Resource,
			Scopes: perms(r.Scopes), SiteIDs: siteIDsU(r.SiteIds), RefreshDays: int(r.RefreshDays), CreatedAt: r.CreatedAt,
			LastUsedAt: r.LastUsedAt, ExpiresAt: r.GrantExpiresAt, RevokedAt: r.RevokedAt, Restrictions: restrictionsOf(r.Restrictions),
			AALFromIdP: r.AalFromIdp,
		}, nil
}

func (db *DB) OAuthGrant(ctx context.Context, orgID uint32, id int64) (oauth.Grant, error) {
	r, err := db.q.OAuthGrantByID(authz.WithTenant(ctx, orgID), id)
	if err != nil {
		return oauth.Grant{}, iamErr("oauth grant", err)
	}
	return oauth.Grant{
		ID: r.ID, OrgID: uint32(r.OrgID), UserID: r.UserID, ClientID: r.ClientID, Resource: r.Resource,
		Scopes: perms(r.Scopes), SiteIDs: siteIDsU(r.SiteIds), RefreshDays: int(r.RefreshDays), CreatedAt: r.CreatedAt,
		LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt, RevokedAt: r.RevokedAt, Restrictions: restrictionsOf(r.Restrictions),
		AALFromIdP: r.AalFromIdp,
	}, nil
}

func (db *DB) RotateOAuthRefresh(ctx context.Context, oldHash []byte, access, refresh oauth.Token) error {
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.UseOAuthToken(ctx, oldHash)
		if err != nil {
			return iamErr("use oauth token", err)
		}
		if n == 0 {
			return oauth.ErrUsed
		}
		if err := q.TouchOAuthGrant(ctx, access.GrantID); err != nil {
			return iamErr("touch oauth grant", err)
		}
		return insertTokens(ctx, q, access.GrantID, access, refresh)
	})
}

func (db *DB) RevokeOAuthGrant(ctx context.Context, id int64) error {
	_, err := db.q.RevokeOAuthGrant(ctx, id) // revoking twice is fine
	return iamErr("revoke oauth grant", err)
}

func (db *DB) TouchOAuthGrant(ctx context.Context, id int64) error {
	return iamErr("touch oauth grant", db.q.TouchOAuthGrant(ctx, id))
}

func (db *DB) DeleteExpiredOAuth(ctx context.Context, now, dcrCutoff time.Time) error {
	if err := db.q.DeleteExpiredOAuthCodes(ctx, now); err != nil {
		return iamErr("delete oauth codes", err)
	}
	if err := db.q.DeleteExpiredOAuthTokens(ctx, now); err != nil {
		return iamErr("delete oauth tokens", err)
	}
	if err := db.q.DeleteEndedOAuthGrants(ctx, now); err != nil {
		return iamErr("delete oauth grants", err)
	}
	return iamErr("delete unused dcr clients", db.q.DeleteUnusedDCRClients(ctx, &dcrCutoff))
}

func (db *DB) OAuthOrgs(ctx context.Context, ids []uint32) ([]oauth.Org, error) {
	rows, err := db.q.OAuthOrgs(ctx, siteIDs32(ids))
	if err != nil {
		return nil, iamErr("oauth orgs", err)
	}
	out := make([]oauth.Org, len(rows))
	for i, r := range rows {
		out[i] = oauth.Org{ID: uint32(r.ID), Name: r.Name, ClientAllowlist: r.ClientPolicy == "allowlist", AllowedHosts: r.ClientAllowlist}
	}
	return out, nil
}

func (db *DB) ListUserOAuthGrants(ctx context.Context, userID int64) ([]oauth.UserGrant, error) {
	rows, err := db.q.ListUserOAuthGrants(ownCredentials(ctx), userID) // the user's grants in all their orgs (/me)
	if err != nil {
		return nil, iamErr("list oauth grants", err)
	}
	out := make([]oauth.UserGrant, len(rows))
	for i, r := range rows {
		out[i] = oauth.UserGrant{
			ID: r.ID, OrgID: uint32(r.OrgID), OrgName: r.OrgName, ClientID: r.ClientID, ClientName: r.ClientName,
			Registration: r.Registration, LogoURI: r.LogoUri.String, Resource: r.Resource, Scopes: perms(r.Scopes),
			SiteIDs: siteIDsU(r.SiteIds), CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt,
			Restrictions: restrictionsOf(r.Restrictions),
		}
	}
	return out, nil
}

func (db *DB) RevokeUserOAuthGrant(ctx context.Context, userID, id int64) error {
	n, err := db.q.RevokeUserOAuthGrant(ownCredentials(ctx), pgdb.RevokeUserOAuthGrantParams{UserID: userID, ID: id})
	return one("revoke oauth grant", n, err)
}

// SetUserOAuthGrantRestrictions replaces the restrictions of one of the user's live grants (/me).
func (db *DB) SetUserOAuthGrantRestrictions(ctx context.Context, userID, id int64, r authz.Restrictions) error {
	n, err := db.q.SetUserOAuthGrantRestrictions(ownCredentials(ctx), pgdb.SetUserOAuthGrantRestrictionsParams{
		UserID: userID, ID: id, Restrictions: restrictionsJSON(r)})
	return one("set oauth grant restrictions", n, err)
}

func (db *DB) ListOrgOAuthGrants(ctx context.Context, orgID uint32) ([]oauth.UserGrant, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListOrgOAuthGrants(ctx, oid)
	if err != nil {
		return nil, iamErr("list org oauth grants", err)
	}
	out := make([]oauth.UserGrant, len(rows))
	for i, r := range rows {
		out[i] = oauth.UserGrant{
			ID: r.ID, OrgID: orgID, ClientID: r.ClientID, ClientName: r.ClientName, Registration: r.Registration,
			LogoURI: r.LogoUri.String, Resource: r.Resource, Scopes: perms(r.Scopes), SiteIDs: siteIDsU(r.SiteIds),
			CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, ExpiresAt: r.ExpiresAt,
			UserID: r.UserID, UserEmail: r.UserEmail, UserName: r.UserName, Restrictions: restrictionsOf(r.Restrictions),
		}
	}
	return out, nil
}

func (db *DB) RevokeOrgOAuthGrant(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.RevokeOrgOAuthGrant(ctx, pgdb.RevokeOrgOAuthGrantParams{OrgID: oid, ID: id})
	return one("revoke oauth grant", n, err)
}

func (db *DB) RevokeOrgOAuthGrants(ctx context.Context, orgID uint32, resource string) (int64, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return 0, err
	}
	n, err := db.q.RevokeOrgOAuthGrants(ctx, pgdb.RevokeOrgOAuthGrantsParams{OrgID: oid, Resource: resource})
	return n, iamErr("revoke org oauth grants", err)
}
