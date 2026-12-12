package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListCustomDimensions returns the custom dimensions of one site of the org, active first, then by name.
func (db *DB) ListCustomDimensions(ctx context.Context, orgID, siteID uint32) ([]sites.CustomDimension, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListCustomDimensionsBySite(ctx, pgdb.ListCustomDimensionsBySiteParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list custom dimensions: %w", err)
	}
	out := make([]sites.CustomDimension, len(rows))
	for i, r := range rows {
		out[i] = customDimension(r)
	}
	return out, nil
}

// GetCustomDimension returns one custom dimension, or sites.ErrDimensionNotFound.
func (db *DB) GetCustomDimension(ctx context.Context, orgID, siteID uint32, id int64) (sites.CustomDimension, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.CustomDimension{}, sites.ErrDimensionNotFound
	}
	r, err := db.q.GetCustomDimension(ctx, pgdb.GetCustomDimensionParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return sites.CustomDimension{}, dimensionErr("get custom dimension", err)
	}
	return customDimension(r), nil
}

// CreateCustomDimension validates d and stores it for d.SiteID in org orgID. Errors: sites.ErrDimensionNotFound
// (site not the org's), sites.ErrDimensionExists (name or key taken), sites.ErrInvalidDimension.
func (db *DB) CreateCustomDimension(ctx context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	if err := d.Validate(); err != nil {
		return sites.CustomDimension{}, err
	}
	oid, sid, err := ids(orgID, d.SiteID)
	if err != nil {
		return sites.CustomDimension{}, sites.ErrDimensionNotFound
	}
	r, err := db.q.CreateCustomDimension(ctx, pgdb.CreateCustomDimensionParams{
		OrgID: oid, SiteID: sid, Name: d.Name, Key: d.Key, Scope: d.Scope, Description: d.Description, Active: d.Active,
	})
	if err != nil {
		return sites.CustomDimension{}, dimensionErr("create custom dimension", err)
	}
	return customDimension(r), nil
}

// UpdateCustomDimension validates d and replaces the stored dimension d.ID (same errors as CreateCustomDimension).
func (db *DB) UpdateCustomDimension(ctx context.Context, orgID uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	if err := d.Validate(); err != nil {
		return sites.CustomDimension{}, err
	}
	oid, sid, err := ids(orgID, d.SiteID)
	if err != nil {
		return sites.CustomDimension{}, sites.ErrDimensionNotFound
	}
	r, err := db.q.UpdateCustomDimension(ctx, pgdb.UpdateCustomDimensionParams{
		OrgID: oid, SiteID: sid, ID: d.ID, Name: d.Name, Key: d.Key, Scope: d.Scope, Description: d.Description, Active: d.Active,
	})
	if err != nil {
		return sites.CustomDimension{}, dimensionErr("update custom dimension", err)
	}
	return customDimension(r), nil
}

// DeleteCustomDimension deletes a custom dimension (its data stays in the events' props), or returns
// sites.ErrDimensionNotFound.
func (db *DB) DeleteCustomDimension(ctx context.Context, orgID, siteID uint32, id int64) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrDimensionNotFound
	}
	n, err := db.q.DeleteCustomDimension(ctx, pgdb.DeleteCustomDimensionParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return fmt.Errorf("delete custom dimension: %w", err)
	}
	if n == 0 {
		return sites.ErrDimensionNotFound
	}
	return nil
}

// GetSearchParams returns a site's site search parameters, or sites.ErrSiteNotFound.
func (db *DB) GetSearchParams(ctx context.Context, orgID, siteID uint32) ([]string, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, sites.ErrSiteNotFound
	}
	p, err := db.q.GetSiteSearchParams(ctx, pgdb.GetSiteSearchParamsParams{OrgID: oid, ID: sid})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sites.ErrSiteNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get site search params: %w", err)
	}
	return p, nil
}

// UpdateSearchParams normalises and stores a site's site search parameters. Errors: sites.ErrSiteNotFound,
// sites.ErrInvalidSearchParams.
func (db *DB) UpdateSearchParams(ctx context.Context, orgID, siteID uint32, params []string) ([]string, error) {
	params, err := sites.NormalizeSearchParams(params)
	if err != nil {
		return nil, err
	}
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, sites.ErrSiteNotFound
	}
	p, err := db.q.UpdateSiteSearchParams(ctx, pgdb.UpdateSiteSearchParamsParams{OrgID: oid, ID: sid, SearchParams: params})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sites.ErrSiteNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("update site search params: %w", err)
	}
	return p, nil
}

// dimensionErr maps no rows to ErrDimensionNotFound, a unique violation to ErrDimensionExists and a check
// violation (validated first) to ErrInvalidDimension.
func dimensionErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sites.ErrDimensionNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return sites.ErrDimensionExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidDimension, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func customDimension(r pgdb.CustomDimension) sites.CustomDimension {
	return sites.CustomDimension{
		ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Name: r.Name, Key: r.Key, Scope: r.Scope,
		Description: r.Description, Active: r.Active, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
