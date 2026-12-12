package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListFunnelsBySite returns the funnels of one site of the org, active first, then by name.
func (db *DB) ListFunnelsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Funnel, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListFunnelsBySite(ctx, pgdb.ListFunnelsBySiteParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list funnels: %w", err)
	}
	out := make([]sites.Funnel, len(rows))
	for i, r := range rows {
		if out[i], err = funnel(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetFunnel returns one funnel, or sites.ErrFunnelNotFound.
func (db *DB) GetFunnel(ctx context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	r, err := db.q.GetFunnel(ctx, pgdb.GetFunnelParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return sites.Funnel{}, funnelErr("get funnel", err)
	}
	return funnel(r)
}

// CreateFunnel validates f and stores it for f.SiteID in org f.OrgID. Returns sites.ErrFunnelNotFound if the site is
// not the org's, sites.ErrFunnelExists for a duplicate name and sites.ErrInvalidFunnel for bad fields.
func (db *DB) CreateFunnel(ctx context.Context, f sites.Funnel) (sites.Funnel, error) {
	if err := f.Validate(); err != nil {
		return sites.Funnel{}, err
	}
	oid, sid, err := ids(f.OrgID, f.SiteID)
	if err != nil {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	steps, err := json.Marshal(f.Steps)
	if err != nil {
		return sites.Funnel{}, err
	}
	r, err := db.q.CreateFunnel(ctx, pgdb.CreateFunnelParams{
		OrgID: oid, SiteID: sid, Name: f.Name, Steps: steps, WindowSeconds: int32(f.WindowSeconds), Mode: f.Mode, StrictOrder: f.StrictOrder,
	})
	if err != nil {
		return sites.Funnel{}, funnelErr("create funnel", err)
	}
	return funnel(r)
}

// UpdateFunnel validates f and replaces the stored funnel f.ID of f.SiteID in org f.OrgID (same errors as CreateFunnel).
func (db *DB) UpdateFunnel(ctx context.Context, f sites.Funnel) (sites.Funnel, error) {
	if err := f.Validate(); err != nil {
		return sites.Funnel{}, err
	}
	oid, sid, err := ids(f.OrgID, f.SiteID)
	if err != nil {
		return sites.Funnel{}, sites.ErrFunnelNotFound
	}
	steps, err := json.Marshal(f.Steps)
	if err != nil {
		return sites.Funnel{}, err
	}
	r, err := db.q.UpdateFunnel(ctx, pgdb.UpdateFunnelParams{
		OrgID: oid, SiteID: sid, ID: f.ID, Name: f.Name, Steps: steps, WindowSeconds: int32(f.WindowSeconds), Mode: f.Mode,
		StrictOrder: f.StrictOrder, Archived: f.Archived,
	})
	if err != nil {
		return sites.Funnel{}, funnelErr("update funnel", err)
	}
	return funnel(r)
}

// DeleteFunnel deletes a funnel, or returns sites.ErrFunnelNotFound.
func (db *DB) DeleteFunnel(ctx context.Context, orgID, siteID uint32, id int64) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrFunnelNotFound
	}
	n, err := db.q.DeleteFunnel(ctx, pgdb.DeleteFunnelParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return fmt.Errorf("delete funnel: %w", err)
	}
	if n == 0 {
		return sites.ErrFunnelNotFound
	}
	return nil
}

// funnelErr maps no rows and a foreign key violation (site of another org) to ErrFunnelNotFound, a unique violation
// to ErrFunnelExists and a check violation to ErrInvalidFunnel.
func funnelErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23503":
		return sites.ErrFunnelNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return sites.ErrFunnelExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidFunnel, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// funnel maps a row; identity columns are always positive, so the conversions are lossless.
func funnel(r pgdb.Funnel) (sites.Funnel, error) {
	f := sites.Funnel{
		ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Name: r.Name, Archived: r.Archived,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		FunnelDefinition: sites.FunnelDefinition{WindowSeconds: int(r.WindowSeconds), Mode: r.Mode, StrictOrder: r.StrictOrder},
	}
	if err := json.Unmarshal(r.Steps, &f.Steps); err != nil {
		return f, fmt.Errorf("funnel %d steps: %w", r.ID, err)
	}
	return f, nil
}
