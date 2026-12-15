package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListStoreEndpoints returns the store notification endpoints of an app of org orgID.
func (db *DB) ListStoreEndpoints(ctx context.Context, orgID, siteID uint32) ([]sites.StoreEndpoint, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, nil
	}
	rows, err := db.q.ListStoreEndpoints(ctx, pgdb.ListStoreEndpointsParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list store endpoints: %w", err)
	}
	out := make([]sites.StoreEndpoint, len(rows))
	for i, r := range rows {
		out[i] = sites.StoreEndpoint{OrgID: orgID, SiteID: siteID, Store: r.Store, Enabled: r.Enabled,
			ServiceAccount: r.ServiceAccount, CreatedAt: r.CreatedAt, LastReceivedAt: r.LastReceivedAt}
	}
	return out, nil
}

// PutStoreEndpoint creates the endpoint e (e.Hash set) or replaces token and settings of the existing one. Errors:
// sites.ErrSiteNotFound (unknown site, other org, or no app).
func (db *DB) PutStoreEndpoint(ctx context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error) {
	oid, sid, err := ids(e.OrgID, e.SiteID)
	if err != nil {
		return e, sites.ErrSiteNotFound
	}
	r, err := db.q.PutStoreEndpoint(ctx, pgdb.PutStoreEndpointParams{OrgID: oid, SiteID: sid, Store: e.Store, Hash: e.Hash,
		Enabled: e.Enabled, ServiceAccount: e.ServiceAccount})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return e, sites.ErrSiteNotFound
	case err != nil:
		return e, fmt.Errorf("put store endpoint: %w", err)
	}
	e.Enabled, e.ServiceAccount, e.CreatedAt, e.LastReceivedAt = r.Enabled, r.ServiceAccount, r.CreatedAt, r.LastReceivedAt
	return e, nil
}

// UpdateStoreEndpoint changes enabled and service account of an existing endpoint. Errors:
// sites.ErrStoreEndpointNotFound.
func (db *DB) UpdateStoreEndpoint(ctx context.Context, e sites.StoreEndpoint) (sites.StoreEndpoint, error) {
	oid, sid, err := ids(e.OrgID, e.SiteID)
	if err != nil {
		return e, sites.ErrStoreEndpointNotFound
	}
	r, err := db.q.UpdateStoreEndpoint(ctx, pgdb.UpdateStoreEndpointParams{OrgID: oid, SiteID: sid, Store: e.Store,
		Enabled: e.Enabled, ServiceAccount: e.ServiceAccount})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return e, sites.ErrStoreEndpointNotFound
	case err != nil:
		return e, fmt.Errorf("update store endpoint: %w", err)
	}
	e.Enabled, e.ServiceAccount, e.CreatedAt, e.LastReceivedAt = r.Enabled, r.ServiceAccount, r.CreatedAt, r.LastReceivedAt
	return e, nil
}

// DeleteStoreEndpoint removes an endpoint (its URL stops working). Errors: sites.ErrStoreEndpointNotFound.
func (db *DB) DeleteStoreEndpoint(ctx context.Context, orgID, siteID uint32, store string) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrStoreEndpointNotFound
	}
	n, err := db.q.DeleteStoreEndpoint(ctx, pgdb.DeleteStoreEndpointParams{OrgID: oid, SiteID: sid, Store: store})
	switch {
	case err != nil:
		return fmt.Errorf("delete store endpoint: %w", err)
	case n == 0:
		return sites.ErrStoreEndpointNotFound
	}
	return nil
}

// StoreEndpoint returns the endpoint of store whose token has the hex SHA-256 hash (call with system scope: the
// token decides the org). Errors: sites.ErrStoreEndpointNotFound.
func (db *DB) StoreEndpoint(ctx context.Context, store, hash string) (sites.StoreEndpoint, error) {
	r, err := db.q.StoreEndpointByHash(ctx, pgdb.StoreEndpointByHashParams{Store: store, Hash: hash})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sites.StoreEndpoint{}, sites.ErrStoreEndpointNotFound
	case err != nil:
		return sites.StoreEndpoint{}, fmt.Errorf("store endpoint: %w", err)
	}
	return sites.StoreEndpoint{OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Store: store, Enabled: r.Enabled, //nolint:gosec // ids
		ServiceAccount: r.ServiceAccount}, nil
}

// StoreReceived stamps the endpoint's last notification.
func (db *DB) StoreReceived(ctx context.Context, siteID uint32, store string, at time.Time) error {
	sid, err := dbID(siteID)
	if err != nil {
		return err
	}
	return db.q.TouchStoreEndpoint(ctx, pgdb.TouchStoreEndpointParams{SiteID: sid, Store: store, LastReceivedAt: &at})
}

// RememberStore records key for the site's store and reports whether it is new; it first drops what is past its
// keeping time (notification ids 30 days, trial states a year).
func (db *DB) RememberStore(ctx context.Context, siteID uint32, store, key string, trial bool) (bool, error) {
	sid, err := dbID(siteID)
	if err != nil {
		return false, err
	}
	if err := db.q.PruneStoreNotifications(ctx); err != nil {
		return false, fmt.Errorf("prune store notifications: %w", err)
	}
	n, err := db.q.RememberStoreNotification(ctx, pgdb.RememberStoreNotificationParams{SiteID: sid, Store: store, Key: key, Trial: trial})
	if err != nil {
		return false, fmt.Errorf("remember store notification: %w", err)
	}
	return n > 0, nil
}

// SeenStore reports whether key is recorded for the site's store.
func (db *DB) SeenStore(ctx context.Context, siteID uint32, store, key string) (bool, error) {
	sid, err := dbID(siteID)
	if err != nil {
		return false, err
	}
	return db.q.SeenStoreNotification(ctx, pgdb.SeenStoreNotificationParams{SiteID: sid, Store: store, Key: key})
}

// ForgetStore removes key and reports whether it was recorded.
func (db *DB) ForgetStore(ctx context.Context, siteID uint32, store, key string) (bool, error) {
	sid, err := dbID(siteID)
	if err != nil {
		return false, err
	}
	n, err := db.q.ForgetStoreNotification(ctx, pgdb.ForgetStoreNotificationParams{SiteID: sid, Store: store, Key: key})
	return n > 0, err
}
