package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListSegments returns the segments of a site and the org's all-sites segments that are shared or owned by o.
func (db *DB) ListSegments(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Segment, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListSegments(ctx, pgdb.ListSegmentsParams{
		OrgID: oid, SiteID: pgtype.Int4{Int32: sid, Valid: true}, UserID: id8(o.UserID), ServiceAccountID: id8(o.ServiceAccountID),
	})
	if err != nil {
		return nil, fmt.Errorf("list segments: %w", err)
	}
	out := make([]sites.Segment, len(rows))
	for i, r := range rows {
		out[i] = segment(r)
	}
	return out, nil
}

// GetSegment returns a segment of org orgID, or sites.ErrSegmentNotFound.
func (db *DB) GetSegment(ctx context.Context, orgID uint32, id int64) (sites.Segment, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.Segment{}, sites.ErrSegmentNotFound
	}
	r, err := db.q.GetSegment(ctx, pgdb.GetSegmentParams{ID: id, OrgID: oid})
	if err != nil {
		return sites.Segment{}, segmentErr("get segment", err)
	}
	return segment(r), nil
}

// CreateSegment validates s and stores it. Returns sites.ErrSegmentNotFound if s.SiteID is not a site of s.OrgID,
// sites.ErrSegmentExists for a duplicate name and sites.ErrInvalidSegment for bad fields.
func (db *DB) CreateSegment(ctx context.Context, s sites.Segment) (sites.Segment, error) {
	if err := s.Validate(); err != nil {
		return sites.Segment{}, err
	}
	if (s.Owner.UserID != 0 && s.Owner.ServiceAccountID != 0) || (s.Visibility == sites.SegmentPrivate && s.Owner == (sites.Owner{})) {
		return sites.Segment{}, fmt.Errorf("%w: a private segment needs exactly one creator", sites.ErrInvalidSegment)
	}
	oid, err := dbID(s.OrgID)
	if err != nil {
		return sites.Segment{}, sites.ErrSegmentNotFound
	}
	var site pgtype.Int4
	if s.SiteID != nil {
		sid, err := dbID(*s.SiteID)
		if err != nil {
			return sites.Segment{}, sites.ErrSegmentNotFound
		}
		site = pgtype.Int4{Int32: sid, Valid: true}
	}
	r, err := db.q.CreateSegment(ctx, pgdb.CreateSegmentParams{
		OrgID: oid, SiteID: site, Name: s.Name, Description: s.Description, Filter: s.Filter, Visibility: s.Visibility,
		UserID: id8(s.Owner.UserID), ServiceAccountID: id8(s.Owner.ServiceAccountID),
	})
	if err != nil {
		return sites.Segment{}, segmentErr("create segment", err)
	}
	return segment(r), nil
}

// UpdateSegment validates s and replaces name, description, filter and visibility of segment s.ID in s.OrgID.
func (db *DB) UpdateSegment(ctx context.Context, s sites.Segment) (sites.Segment, error) {
	if err := s.Validate(); err != nil {
		return sites.Segment{}, err
	}
	oid, err := dbID(s.OrgID)
	if err != nil {
		return sites.Segment{}, sites.ErrSegmentNotFound
	}
	r, err := db.q.UpdateSegment(ctx, pgdb.UpdateSegmentParams{
		OrgID: oid, ID: s.ID, Name: s.Name, Description: s.Description, Filter: s.Filter, Visibility: s.Visibility,
	})
	if err != nil {
		return sites.Segment{}, segmentErr("update segment", err)
	}
	return segment(r), nil
}

// DeleteSegment deletes a segment of the org, or returns sites.ErrSegmentNotFound.
func (db *DB) DeleteSegment(ctx context.Context, orgID uint32, id int64) error {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.ErrSegmentNotFound
	}
	n, err := db.q.DeleteSegment(ctx, pgdb.DeleteSegmentParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete segment: %w", err)
	}
	if n == 0 {
		return sites.ErrSegmentNotFound
	}
	return nil
}

func id8(id int64) pgtype.Int8 { return pgtype.Int8{Int64: id, Valid: id != 0} }

// segmentErr maps no rows and a foreign key violation (site of another org) to ErrSegmentNotFound, a unique
// violation to ErrSegmentExists and a check violation to ErrInvalidSegment.
func segmentErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23503":
		return sites.ErrSegmentNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return sites.ErrSegmentExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidSegment, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// segment maps a row; identity columns are always positive, so the conversions are lossless.
func segment(r pgdb.Segment) sites.Segment {
	s := sites.Segment{
		ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Description: r.Description, Filter: r.Filter,
		Visibility: r.Visibility, Owner: sites.Owner{UserID: r.CreatedByUserID.Int64, ServiceAccountID: r.CreatedByServiceAccountID.Int64},
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.SiteID.Valid {
		id := uint32(r.SiteID.Int32)
		s.SiteID = &id
	}
	return s
}

// SiteConfigCounts counts the goals, funnels, segments, dashboards, alerts and event webhooks of every site of org
// orgID in one query, n[site] in that order, as the per-site lists count them: segments and dashboards of the site or
// of all sites, shared or owner o's (ListSegments, ListDashboards).
func (db *DB) SiteConfigCounts(ctx context.Context, orgID uint32, o sites.Owner) (map[uint32][]int64, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	const visible = `(x.site_id = s.id OR x.site_id IS NULL) AND (x.visibility = 'org' OR x.created_by_user_id = $2 OR x.created_by_service_account_id = $3)`
	rows, err := db.Pool.Query(ctx, `SELECT s.id,
		(SELECT count(*) FROM goals x WHERE x.org_id = s.org_id AND x.site_id = s.id),
		(SELECT count(*) FROM funnels x WHERE x.org_id = s.org_id AND x.site_id = s.id),
		(SELECT count(*) FROM segments x WHERE x.org_id = s.org_id AND `+visible+`),
		(SELECT count(*) FROM dashboards x WHERE x.org_id = s.org_id AND `+visible+`),
		(SELECT count(*) FROM alerts x WHERE x.org_id = s.org_id AND x.site_id = s.id),
		(SELECT count(*) FROM event_webhooks x WHERE x.org_id = s.org_id AND x.site_id = s.id)
		FROM sites s WHERE s.org_id = $1`, oid, id8(o.UserID), id8(o.ServiceAccountID))
	if err != nil {
		return nil, fmt.Errorf("count site configuration: %w", err)
	}
	out := map[uint32][]int64{}
	var id int32
	n := make([]int64, 6)
	_, err = pgx.ForEachRow(rows, []any{&id, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5]}, func() error {
		out[uint32(max(id, 0))] = slices.Clone(n) //nolint:gosec // serial ids are positive
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("count site configuration: %w", err)
	}
	return out, nil
}
