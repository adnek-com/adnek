package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListSiteKeys returns the publishable keys of a site of org orgID (active first, then revoked).
func (db *DB) ListSiteKeys(ctx context.Context, orgID, siteID uint32) ([]sites.Key, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, nil
	}
	rows, err := db.q.ListSiteKeys(ctx, pgdb.ListSiteKeysParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list site keys: %w", err)
	}
	out := make([]sites.Key, len(rows))
	for i, r := range rows {
		out[i] = siteKey(r, orgID, siteID)
	}
	return out, nil
}

// CreateSiteKey stores k (Name, Hash, Last4, AllowedOrigins, CreatedBy) for a website or app of org k.OrgID.
// Errors: sites.ErrSiteNotFound (unknown site, other org, or a group), sites.ErrInvalidKey.
func (db *DB) CreateSiteKey(ctx context.Context, k sites.Key) (sites.Key, error) {
	oid, sid, err := ids(k.OrgID, k.SiteID)
	if err != nil {
		return sites.Key{}, sites.ErrSiteNotFound
	}
	r, err := db.q.CreateSiteKey(ctx, pgdb.CreateSiteKeyParams{OrgID: oid, SiteID: sid, Name: k.Name, Hash: k.Hash,
		Last4: k.Last4, AllowedOrigins: nonNil(k.AllowedOrigins), CreatedBy: nullID(k.CreatedBy)})
	if err != nil {
		return sites.Key{}, keyErr("create site key", err, sites.ErrSiteNotFound)
	}
	return siteKey(pgdb.ListSiteKeysRow(r), k.OrgID, k.SiteID), nil
}

// UpdateSiteKey changes name and allowed origins of an active key. Errors: sites.ErrKeyNotFound, sites.ErrInvalidKey.
func (db *DB) UpdateSiteKey(ctx context.Context, k sites.Key) (sites.Key, error) {
	oid, sid, err := ids(k.OrgID, k.SiteID)
	if err != nil {
		return sites.Key{}, sites.ErrKeyNotFound
	}
	r, err := db.q.UpdateSiteKey(ctx, pgdb.UpdateSiteKeyParams{OrgID: oid, SiteID: sid, ID: k.ID, Name: k.Name,
		AllowedOrigins: nonNil(k.AllowedOrigins)})
	if err != nil {
		return sites.Key{}, keyErr("update site key", err, sites.ErrKeyNotFound)
	}
	return siteKey(pgdb.ListSiteKeysRow(r), k.OrgID, k.SiteID), nil
}

// RevokeSiteKey revokes an active key of a site of org orgID (sites.ErrKeyNotFound if there is none).
func (db *DB) RevokeSiteKey(ctx context.Context, orgID, siteID uint32, id int64) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrKeyNotFound
	}
	n, err := db.q.RevokeSiteKey(ctx, pgdb.RevokeSiteKeyParams{OrgID: oid, SiteID: sid, ID: id})
	switch {
	case err != nil:
		return fmt.Errorf("revoke site key: %w", err)
	case n == 0:
		return sites.ErrKeyNotFound
	}
	return nil
}

// ActiveSiteKeys returns every org's active keys by hash (the collector's registry; call with system scope).
func (db *DB) ActiveSiteKeys(ctx context.Context) (map[string]sites.Key, error) {
	rows, err := db.q.ActiveSiteKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("active site keys: %w", err)
	}
	out := make(map[string]sites.Key, len(rows))
	for _, r := range rows {
		out[r.Hash] = sites.Key{ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), AllowedOrigins: r.AllowedOrigins}
	}
	return out, nil
}

// TouchSiteKeys sets last_used_at of active keys to now, at most once a minute each.
func (db *DB) TouchSiteKeys(ctx context.Context, keyIDs []int64) error {
	if len(keyIDs) == 0 {
		return nil
	}
	if err := db.q.TouchSiteKeys(ctx, keyIDs); err != nil {
		return fmt.Errorf("touch site keys: %w", err)
	}
	return nil
}

// IngestTokens implements iam.Store.
func (db *DB) IngestTokens(ctx context.Context) ([]iam.Token, error) {
	rows, err := db.q.IngestTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("ingest tokens: %w", err)
	}
	out := make([]iam.Token, len(rows))
	for i, r := range rows {
		out[i] = iam.Token{ID: r.ID, OrgID: uint32(r.OrgID), Kind: r.Kind, ServiceAccountID: r.ServiceAccountID,
			Hash: r.TokenHash, LegacyScopes: r.Scopes, Scopes: perms(r.ScopesV2), SiteIDs: uint32s(r.SiteIds),
			ExpiresAt: r.ExpiresAt, OwnerActive: r.OwnerActive}
	}
	return out, nil
}

// TouchTokens implements iam.Store.
func (db *DB) TouchTokens(ctx context.Context, tokenIDs []int64) error {
	if err := db.q.TouchTokens(ctx, tokenIDs); err != nil {
		return fmt.Errorf("touch tokens: %w", err)
	}
	return nil
}

func siteKey(r pgdb.ListSiteKeysRow, orgID, siteID uint32) sites.Key {
	return sites.Key{ID: r.ID, OrgID: orgID, SiteID: siteID, Name: r.Name, Last4: r.Last4, AllowedOrigins: nonNil(r.AllowedOrigins),
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, RevokedAt: r.RevokedAt}
}

// keyErr maps no row to notFound and CHECK violations to sites.ErrInvalidKey.
func keyErr(op string, err, notFound error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return notFound
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidKey, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}
