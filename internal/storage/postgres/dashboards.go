package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListDashboards returns the dashboards of a site and the org's all-sites dashboards that are shared or owned by o.
func (db *DB) ListDashboards(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Dashboard, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListDashboards(ctx, pgdb.ListDashboardsParams{
		OrgID: oid, SiteID: pgtype.Int4{Int32: sid, Valid: true}, UserID: id8(o.UserID), ServiceAccountID: id8(o.ServiceAccountID),
	})
	if err != nil {
		return nil, fmt.Errorf("list dashboards: %w", err)
	}
	out := make([]sites.Dashboard, 0, len(rows))
	for _, r := range rows {
		d, err := dashboard(r)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// GetDashboard returns a dashboard of any org (the caller authorizes on its OrgID), or sites.ErrDashboardNotFound.
func (db *DB) GetDashboard(ctx context.Context, id int64) (sites.Dashboard, error) {
	r, err := db.q.GetDashboard(ctx, id)
	if err != nil {
		return sites.Dashboard{}, dashboardErr("get dashboard", err)
	}
	return dashboard(r)
}

// CreateDashboard validates d and stores it. Returns sites.ErrDashboardNotFound if d.SiteID is not a site of d.OrgID.
func (db *DB) CreateDashboard(ctx context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	if err := d.Validate(); err != nil {
		return sites.Dashboard{}, err
	}
	if (d.Owner.UserID != 0 && d.Owner.ServiceAccountID != 0) || (d.Visibility == sites.SegmentPrivate && d.Owner == (sites.Owner{})) {
		return sites.Dashboard{}, fmt.Errorf("%w: a private dashboard needs exactly one creator", sites.ErrInvalidDashboard)
	}
	oid, err := dbID(d.OrgID)
	if err != nil {
		return sites.Dashboard{}, sites.ErrDashboardNotFound
	}
	var site pgtype.Int4
	if d.SiteID != nil {
		sid, err := dbID(*d.SiteID)
		if err != nil {
			return sites.Dashboard{}, sites.ErrDashboardNotFound
		}
		site = pgtype.Int4{Int32: sid, Valid: true}
	}
	layout, err := json.Marshal(d.Widgets)
	if err != nil {
		return sites.Dashboard{}, err
	}
	r, err := db.q.CreateDashboard(ctx, pgdb.CreateDashboardParams{
		OrgID: oid, SiteID: site, Name: d.Name, Layout: layout, Visibility: d.Visibility,
		UserID: id8(d.Owner.UserID), ServiceAccountID: id8(d.Owner.ServiceAccountID),
	})
	if err != nil {
		return sites.Dashboard{}, dashboardErr("create dashboard", err)
	}
	return dashboard(r)
}

// UpdateDashboard validates d and replaces name, widgets and visibility of dashboard d.ID in d.OrgID.
func (db *DB) UpdateDashboard(ctx context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	if err := d.Validate(); err != nil {
		return sites.Dashboard{}, err
	}
	oid, err := dbID(d.OrgID)
	if err != nil {
		return sites.Dashboard{}, sites.ErrDashboardNotFound
	}
	layout, err := json.Marshal(d.Widgets)
	if err != nil {
		return sites.Dashboard{}, err
	}
	r, err := db.q.UpdateDashboard(ctx, pgdb.UpdateDashboardParams{OrgID: oid, ID: d.ID, Name: d.Name, Layout: layout, Visibility: d.Visibility})
	if err != nil {
		return sites.Dashboard{}, dashboardErr("update dashboard", err)
	}
	return dashboard(r)
}

// DeleteDashboard deletes a dashboard of the org (and its share links), or returns sites.ErrDashboardNotFound.
func (db *DB) DeleteDashboard(ctx context.Context, orgID uint32, id int64) error {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.ErrDashboardNotFound
	}
	n, err := db.q.DeleteDashboard(ctx, pgdb.DeleteDashboardParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete dashboard: %w", err)
	}
	if n == 0 {
		return sites.ErrDashboardNotFound
	}
	return nil
}

// ListDashboardShares returns the unrevoked links of a dashboard of the org, newest first.
func (db *DB) ListDashboardShares(ctx context.Context, orgID uint32, dashboardID int64) ([]sites.DashboardShare, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, sites.ErrDashboardNotFound
	}
	rows, err := db.q.ListDashboardShares(ctx, pgdb.ListDashboardSharesParams{OrgID: oid, DashboardID: dashboardID})
	if err != nil {
		return nil, fmt.Errorf("list dashboard shares: %w", err)
	}
	out := make([]sites.DashboardShare, len(rows))
	for i, r := range rows {
		out[i] = share(r)
	}
	return out, nil
}

// CreateDashboardShare validates s and stores it; sites.ErrDashboardNotFound if the dashboard or site is not in s.OrgID.
func (db *DB) CreateDashboardShare(ctx context.Context, s sites.DashboardShare) (sites.DashboardShare, error) {
	if err := s.Validate(); err != nil {
		return sites.DashboardShare{}, err
	}
	oid, sid, err := ids(s.OrgID, s.SiteID)
	if err != nil {
		return sites.DashboardShare{}, sites.ErrDashboardNotFound
	}
	day := func(v string) pgtype.Date {
		t, err := time.Parse(time.DateOnly, v)
		return pgtype.Date{Time: t, Valid: err == nil}
	}
	r, err := db.q.CreateDashboardShare(ctx, pgdb.CreateDashboardShareParams{
		OrgID: oid, DashboardID: s.DashboardID, SiteID: sid, TokenHash: s.TokenHash, TokenHint: s.Hint,
		Period: s.Period, PeriodFrom: day(s.From), PeriodTo: day(s.To), Compare: s.Compare, Filter: s.Filter,
		EmbedOrigins: s.EmbedOrigins, UserID: id8(s.Owner.UserID), ServiceAccountID: id8(s.Owner.ServiceAccountID),
		ExpiresAt: s.ExpiresAt,
	})
	if err != nil {
		return sites.DashboardShare{}, dashboardErr("create dashboard share", err)
	}
	return share(r), nil
}

// RevokeDashboardShare revokes an active link of a dashboard of the org; sites.ErrDashboardNotFound if there is none.
func (db *DB) RevokeDashboardShare(ctx context.Context, orgID uint32, dashboardID, id int64) (sites.DashboardShare, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.DashboardShare{}, sites.ErrDashboardNotFound
	}
	r, err := db.q.RevokeDashboardShare(ctx, pgdb.RevokeDashboardShareParams{OrgID: oid, DashboardID: dashboardID, ID: id})
	if err != nil {
		return sites.DashboardShare{}, dashboardErr("revoke dashboard share", err)
	}
	return share(r), nil
}

// DashboardShareByToken returns the active link with this token hash and its dashboard, or
// sites.ErrDashboardNotFound (unknown, revoked and expired links alike).
func (db *DB) DashboardShareByToken(ctx context.Context, tokenHash string) (sites.DashboardShare, sites.Dashboard, error) {
	r, err := db.q.GetDashboardShareByToken(ctx, tokenHash)
	if err != nil {
		return sites.DashboardShare{}, sites.Dashboard{}, dashboardErr("dashboard share by token", err)
	}
	s := share(r)
	d, err := db.GetDashboard(authz.WithTenant(ctx, s.OrgID), s.DashboardID) // the share's org, found by its token
	if err == nil && d.OrgID != s.OrgID {
		err = sites.ErrDashboardNotFound // unreachable: CreateDashboardShare copies the dashboard's org
	}
	return s, d, err
}

// dashboardErr maps no rows and a foreign key violation (site of another org) to ErrDashboardNotFound and a
// check violation to ErrInvalidDashboard.
func dashboardErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23503":
		return sites.ErrDashboardNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidDashboard, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// dashboard maps a row; identity columns are always positive, so the conversions are lossless.
func dashboard(r pgdb.Dashboard) (sites.Dashboard, error) {
	d := sites.Dashboard{
		ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Visibility: r.Visibility,
		Owner:     sites.Owner{UserID: r.CreatedByUserID.Int64, ServiceAccountID: r.CreatedByServiceAccountID.Int64},
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Widgets: []sites.Widget{},
	}
	if r.SiteID.Valid {
		id := uint32(r.SiteID.Int32)
		d.SiteID = &id
	}
	if err := json.Unmarshal(r.Layout, &d.Widgets); err != nil {
		return d, fmt.Errorf("dashboard %d layout: %w", r.ID, err)
	}
	return d, nil
}

func share(r pgdb.DashboardShare) sites.DashboardShare {
	s := sites.DashboardShare{
		ID: r.ID, OrgID: uint32(r.OrgID), DashboardID: r.DashboardID, SiteID: uint32(r.SiteID), TokenHash: r.TokenHash,
		Hint: r.TokenHint, Period: r.Period, Compare: r.Compare, Filter: r.Filter, EmbedOrigins: r.EmbedOrigins,
		Owner:     sites.Owner{UserID: r.CreatedByUserID.Int64, ServiceAccountID: r.CreatedByServiceAccountID.Int64},
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, RevokedAt: r.RevokedAt, LastUsedAt: r.LastUsedAt,
	}
	if r.PeriodFrom.Valid {
		s.From = r.PeriodFrom.Time.Format(time.DateOnly)
	}
	if r.PeriodTo.Valid {
		s.To = r.PeriodTo.Time.Format(time.DateOnly)
	}
	if s.EmbedOrigins == nil {
		s.EmbedOrigins = []string{}
	}
	return s
}
