package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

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
	return site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.TrackingHostVerified, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample), nil
}

// UpdateSite validates and normalises s and stores its name, domain, timezone, currency, visitor-log switch and
// tracking host for site s.ID of org orgID. Errors: sites.ErrInvalidSite, sites.ErrSiteExists, sites.ErrSiteNotFound.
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
	return site(r.ID, r.OrgID, r.Name, r.Domain, r.Timezone, r.Currency, r.VisitorLogEnabled, r.TrackingHost, r.TrackingHostStrict, r.TrackingHostVerified, r.Kind, r.Features, r.CrossSite, r.AllSites, r.HeatmapSample), nil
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

// TrashSite moves site siteID of org orgID to the trash (00118): hidden everywhere until RestoreSite or the purge.
// Returns sites.ErrSiteNotFound for unknown, already trashed and automatic group sites.
func (db *DB) TrashSite(ctx context.Context, orgID, siteID uint32) error {
	return db.siteRows(ctx, orgID, siteID, db.q.TrashSite)
}

// RestoreSite takes site siteID of org orgID out of the trash. Returns sites.ErrSiteNotFound when it is not there.
func (db *DB) RestoreSite(ctx context.Context, orgID, siteID uint32) error {
	return db.siteRows(ctx, orgID, siteID, func(ctx context.Context, a pgdb.TrashSiteParams) (int64, error) {
		return db.q.RestoreSite(ctx, pgdb.RestoreSiteParams(a))
	})
}

func (db *DB) siteRows(ctx context.Context, orgID, siteID uint32, f func(context.Context, pgdb.TrashSiteParams) (int64, error)) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrSiteNotFound
	}
	n, err := f(ctx, pgdb.TrashSiteParams{OrgID: oid, ID: sid})
	if err != nil {
		return fmt.Errorf("site trash: %w", err)
	}
	if n == 0 {
		return sites.ErrSiteNotFound
	}
	return nil
}

// TrashedSites lists the trashed sites of org orgID, newest first.
func (db *DB) TrashedSites(ctx context.Context, orgID uint32) ([]sites.TrashedSite, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.TrashedSites(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("trashed sites: %w", err)
	}
	out := make([]sites.TrashedSite, len(rows))
	for i, r := range rows {
		out[i] = sites.TrashedSite{ID: uint32(r.ID), OrgID: uint32(r.OrgID), Name: r.Name, Domain: r.Domain, Kind: r.Kind, //nolint:gosec // G115: ids are positive
			DeletedAt: r.DeletedAt, PurgeAt: r.DeletedAt.Add(sites.TrashRetention)}
	}
	return out, nil
}

// PurgeTrashedSites deletes the sites trashed before cutoff for good (their events are queued for deletion by the
// pending_site_deletions trigger) and returns them.
func (db *DB) PurgeTrashedSites(ctx context.Context, cutoff time.Time) ([]sites.Site, error) {
	rows, err := db.q.PurgeTrashedSites(ctx, cutoff)
	if err != nil {
		return nil, fmt.Errorf("purge trashed sites: %w", err)
	}
	out := make([]sites.Site, len(rows))
	for i, r := range rows {
		out[i] = sites.Site{ID: uint32(r.ID), OrgID: uint32(r.OrgID), Name: r.Name} //nolint:gosec // G115: ids are positive
	}
	return out, nil
}

// siteWriteErr maps the unique domain index to sites.ErrSiteExists, a check constraint to sites.ErrInvalidSite with
// its name (a value the code accepts but the database does not, e.g. a feature its check lacks: the 422 says which,
// not a bare 500) and an unknown org to ErrNotFound.
func siteWriteErr(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "sites_org_domain_key":
		return sites.ErrSiteExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: the database refused the value (check %s); are all migrations applied?", sites.ErrInvalidSite, pgErr.ConstraintName)
	}
	return mapErr(err)
}

// TrackingHostClaim returns org orgID's claim on a tracking host (migration 00137), or ErrNotFound (and sites.ErrNoHostClaim).
func (db *DB) TrackingHostClaim(ctx context.Context, orgID uint32, host string) (sites.HostClaim, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.HostClaim{}, ErrNotFound
	}
	r, err := db.q.TrackingHostClaim(ctx, pgdb.TrackingHostClaimParams{OrgID: oid, Host: host})
	if errors.Is(err, pgx.ErrNoRows) {
		return sites.HostClaim{}, fmt.Errorf("%w: %w", ErrNotFound, sites.ErrNoHostClaim)
	}
	if err != nil {
		return sites.HostClaim{}, fmt.Errorf("tracking host claim: %w", err)
	}
	return sites.HostClaim{OrgID: orgID, Host: host, Token: r.Token, Verified: r.VerifiedAt != nil}, nil
}

// RecordHostProof implements sites.HostProofStore: proven marks the claim and the org's sites with the host verified
// (sites.ErrTrackingHostTaken when another org verified it first, ErrNotFound without a claim); else it notes the check.
func (db *DB) RecordHostProof(ctx context.Context, orgID uint32, host string, proven bool) error {
	oid, err := dbID(orgID)
	if err != nil {
		return ErrNotFound
	}
	if !proven {
		return db.q.TrackingHostChecked(ctx, pgdb.TrackingHostCheckedParams{OrgID: oid, Host: host})
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.VerifyTrackingHost(ctx, pgdb.VerifyTrackingHostParams{OrgID: oid, Host: host})
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "tracking_host_claims_verified_key":
			return sites.ErrTrackingHostTaken
		case err != nil:
			return fmt.Errorf("verify tracking host: %w", err)
		case n == 0:
			return ErrNotFound
		}
		if err := q.FlagVerifiedSites(ctx, pgdb.FlagVerifiedSitesParams{OrgID: oid, Host: pgtype.Text{String: host, Valid: true}}); err != nil {
			return fmt.Errorf("flag verified sites: %w", err)
		}
		return nil
	})
}

// PendingTrackingHosts implements sites.HostProofStore (ctx: system scope, the claims of every org).
func (db *DB) PendingTrackingHosts(ctx context.Context, n int) ([]sites.HostClaim, error) {
	rows, err := db.q.PendingTrackingHosts(ctx, int32(min(n, 1000))) //nolint:gosec // G115: capped
	if err != nil {
		return nil, fmt.Errorf("pending tracking hosts: %w", err)
	}
	out := make([]sites.HostClaim, len(rows))
	for i, r := range rows {
		out[i] = sites.HostClaim{OrgID: uint32(r.OrgID), Host: r.Host, Token: r.Token} //nolint:gosec // G115: ids are positive
	}
	return out, nil
}
