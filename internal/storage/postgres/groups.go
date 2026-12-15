package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/sites"
)

// Cross-site visitors (migration 00070): the org setting and the per-site include switch. Plain pgx: small, fixed
// queries.

// OrgCrossSite returns the cross-site visitors setting of org orgID, or ErrNotFound.
func (db *DB) OrgCrossSite(ctx context.Context, orgID uint32) (sites.OrgCrossSite, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.OrgCrossSite{}, ErrNotFound
	}
	var v sites.OrgCrossSite
	err = db.Pool.QueryRow(ctx, `SELECT cross_site_cookieless, cross_site_consented, cross_site_user_ids, cross_site_confirmed_at,
 cross_site_confirmed_by FROM orgs WHERE id = $1`, oid).Scan(&v.Cookieless, &v.Consented, &v.UserIDs, &v.ConfirmedAt, &v.ConfirmedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, fmt.Errorf("org cross-site visitors: %w", err)
	}
	return v, nil
}

// SetOrgCrossSite stores the mechanisms of org orgID; confirm records a new controller confirmation by userID (0: none,
// a service account). Returns the stored setting, or ErrNotFound.
func (db *DB) SetOrgCrossSite(ctx context.Context, orgID uint32, v sites.CrossSiteVisitors, confirm bool, userID int64) (sites.OrgCrossSite, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.OrgCrossSite{}, ErrNotFound
	}
	var by *int64
	if userID != 0 {
		by = &userID
	}
	out := sites.OrgCrossSite{CrossSiteVisitors: v}
	err = db.Pool.QueryRow(ctx, `UPDATE orgs SET cross_site_cookieless = $2, cross_site_consented = $3, cross_site_user_ids = $4,
 cross_site_confirmed_at = CASE WHEN $5 THEN now() ELSE cross_site_confirmed_at END,
 cross_site_confirmed_by = CASE WHEN $5 THEN $6 ELSE cross_site_confirmed_by END
 WHERE id = $1 RETURNING cross_site_confirmed_at, cross_site_confirmed_by`,
		oid, v.Cookieless, v.Consented, v.UserIDs, confirm, by).Scan(&out.ConfirmedAt, &out.ConfirmedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, fmt.Errorf("set org cross-site visitors: %w", err)
	}
	return out, nil
}

// CrossSiteHosts returns the domains and allowed hosts of org orgID's websites included in cross-site visitors: with
// consented ids shared, every included website's snippet lists them in data-cross-domain.
func (db *DB) CrossSiteHosts(ctx context.Context, orgID uint32) ([]string, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, `SELECT h FROM (SELECT domain AS h, id FROM sites WHERE org_id = $1 AND kind = 'website' AND cross_site AND deleted_at IS NULL
 UNION ALL SELECT unnest(allowed_hosts), id FROM sites WHERE org_id = $1 AND kind = 'website' AND cross_site AND deleted_at IS NULL) x WHERE h <> '' ORDER BY id, h`, oid)
	if err != nil {
		return nil, fmt.Errorf("cross-site hosts: %w", err)
	}
	hosts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("cross-site hosts: %w", err)
	}
	out := []string{}
	for _, h := range hosts {
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out, nil
}

// ListRegistrySites is ListTrackedSitesWithPrivacy with the cross-site identity of each included site attached
// (sites.AttachCrossSite): the collector's registry, so identity sharing follows setting changes within the refresh
// interval.
func (db *DB) ListRegistrySites(ctx context.Context) ([]sites.Site, error) {
	list, err := db.ListTrackedSitesWithPrivacy(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, `SELECT id, cross_site_cookieless, cross_site_consented, cross_site_user_ids FROM orgs
 WHERE cross_site_cookieless OR cross_site_consented OR cross_site_user_ids`)
	if err != nil {
		return nil, fmt.Errorf("list cross-site visitors: %w", err)
	}
	defer rows.Close()
	orgs := map[uint32]sites.CrossSiteVisitors{}
	for rows.Next() {
		var id int32
		var v sites.CrossSiteVisitors
		if err := rows.Scan(&id, &v.Cookieless, &v.Consented, &v.UserIDs); err != nil {
			return nil, fmt.Errorf("scan cross-site visitors: %w", err)
		}
		orgs[uint32(id)] = v
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list cross-site visitors: %w", err)
	}
	sites.AttachCrossSite(list, orgs)
	trashed, err := db.q.TrashedSiteIDs(ctx) // the registry drops their events (sites.Site.Trashed)
	if err != nil {
		return nil, fmt.Errorf("list trashed sites: %w", err)
	}
	for _, r := range trashed {
		list = append(list, sites.Site{ID: uint32(r.ID), OrgID: uint32(r.OrgID), Trashed: true}) //nolint:gosec // G115: ids are positive
	}
	return list, nil
}

// MaxSiteGroupID returns the highest id ever issued to a former site group (0 if there never was one), deleted groups
// included: GDPR searches by user id try the hash of every group a site may have been in before 0.1.0 (SEC-07).
func (db *DB) MaxSiteGroupID(ctx context.Context) (uint32, error) {
	var n int64
	err := db.Pool.QueryRow(ctx,
		`SELECT coalesce(pg_sequence_last_value(pg_get_serial_sequence('site_groups', 'id')), 0)`).Scan(&n)
	return uint32(n), err
}
