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

// AddSite validates and normalises s (sites.Site.Normalize) and creates it in org orgID with the default
// privacy settings. Errors: sites.ErrInvalidSite, sites.ErrSiteExists (same domain in the org), ErrNotFound
// (unknown org).
func (db *DB) AddSite(ctx context.Context, orgID uint32, s sites.Site) (sites.Site, error) {
	if err := s.Normalize(); err != nil {
		return sites.Site{}, err
	}
	oid, err := dbID(orgID)
	if err != nil {
		return sites.Site{}, err
	}
	r, err := db.q.CreateSite(ctx, pgdb.CreateSiteParams{OrgID: oid, Name: s.Name, Domain: s.Domain, Timezone: s.Timezone, Currency: s.Currency,
		TrackingHost: s.TrackingHost, TrackingHostStrict: s.TrackingHostStrict, Kind: s.Kind, Features: s.FeatureList()})
	if err != nil {
		return sites.Site{}, fmt.Errorf("add site: %w", siteWriteErr(err))
	}
	return site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample), nil
}

// UpdateSite validates and normalises s and stores its name, domain, timezone, currency, visitor-log switch and
// tracking host for site s.ID of org orgID. Errors: sites.ErrInvalidSite, sites.ErrSiteExists,
// sites.ErrTrackingHostTaken, sites.ErrSiteNotFound.
func (db *DB) UpdateSite(ctx context.Context, orgID uint32, s sites.Site) (sites.Site, error) {
	if err := s.Normalize(); err != nil {
		return sites.Site{}, err
	}
	oid, sid, err := ids(orgID, s.ID)
	if err != nil {
		return sites.Site{}, sites.ErrSiteNotFound
	}
	r, err := db.q.UpdateSite(ctx, pgdb.UpdateSiteParams{
		OrgID: oid, ID: sid, Name: s.Name, Domain: s.Domain, Timezone: s.Timezone, Currency: s.Currency,
		VisitorLogEnabled: s.VisitorLogEnabled, TrackingHost: s.TrackingHost, TrackingHostStrict: s.TrackingHostStrict,
		Features: s.FeatureList(), CrossSite: s.CrossSite, HeatmapSample: int16(s.HeatmapSample), //nolint:gosec // G115: Normalize keeps it 1-100
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return sites.Site{}, sites.ErrSiteNotFound
	}
	if err != nil {
		return sites.Site{}, fmt.Errorf("update site: %w", siteWriteErr(err))
	}
	return site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample), nil
}

// DeleteSite deletes site siteID of org orgID with its goals, privacy settings and site grants (ON DELETE
// CASCADE). Its events live in ClickHouse and are deleted separately. Returns sites.ErrSiteNotFound.
func (db *DB) DeleteSite(ctx context.Context, orgID, siteID uint32) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrSiteNotFound
	}
	n, err := db.q.DeleteSite(ctx, pgdb.DeleteSiteParams{OrgID: oid, ID: sid})
	if err != nil {
		return fmt.Errorf("delete site: %w", err)
	}
	if n == 0 {
		return sites.ErrSiteNotFound
	}
	return nil
}

// siteWriteErr maps the unique domain index to sites.ErrSiteExists, the tracking host exclusion constraint to
// sites.ErrTrackingHostTaken, a check constraint to sites.ErrInvalidSite with its name (a value the code accepts
// but the database does not, e.g. a feature its check lacks: the 422 says which, not a bare 500) and an unknown org
// to ErrNotFound.
func siteWriteErr(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "sites_org_domain_key":
		return sites.ErrSiteExists
	case errors.As(err, &pgErr) && pgErr.Code == "23P01" && pgErr.ConstraintName == "sites_tracking_host_org_excl":
		return sites.ErrTrackingHostTaken
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: the database refused the value (check %s); are all migrations applied?", sites.ErrInvalidSite, pgErr.ConstraintName)
	}
	return mapErr(err)
}
