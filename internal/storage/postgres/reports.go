package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// Saved reports, annotations and groups.

// ListCustomReports returns the saved reports of a site that are shared or owned by o.
func (db *DB) ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListCustomReports(ctx, pgdb.ListCustomReportsParams{OrgID: oid, SiteID: sid, UserID: id8(o.UserID), ServiceAccountID: id8(o.ServiceAccountID)})
	if err != nil {
		return nil, fmt.Errorf("list reports: %w", err)
	}
	out := make([]sites.CustomReport, 0, len(rows))
	for _, r := range rows {
		cr, err := customReport(r)
		if err != nil {
			return nil, err
		}
		out = append(out, cr)
	}
	return out, nil
}

// GetCustomReport returns a saved report of org orgID, or sites.ErrReportNotFound.
func (db *DB) GetCustomReport(ctx context.Context, orgID uint32, id int64) (sites.CustomReport, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.CustomReport{}, sites.ErrReportNotFound
	}
	r, err := db.q.GetCustomReport(ctx, pgdb.GetCustomReportParams{ID: id, OrgID: oid})
	if err != nil {
		return sites.CustomReport{}, reportErr("get report", err, sites.ErrReportNotFound, sites.ErrInvalidReport)
	}
	return customReport(r)
}

// CreateCustomReport validates r and stores it; sites.ErrReportNotFound if r.SiteID is not a site of r.OrgID.
func (db *DB) CreateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error) {
	if err := r.Validate(); err != nil {
		return sites.CustomReport{}, err
	}
	oid, sid, err := ids(r.OrgID, r.SiteID)
	if err != nil {
		return sites.CustomReport{}, sites.ErrReportNotFound
	}
	def, err := json.Marshal(r.Definition)
	if err != nil {
		return sites.CustomReport{}, err
	}
	row, err := db.q.CreateCustomReport(ctx, pgdb.CreateCustomReportParams{OrgID: oid, SiteID: sid, Name: r.Name,
		Description: r.Description, Definition: def, Visibility: r.Visibility, UserID: id8(r.Owner.UserID), ServiceAccountID: id8(r.Owner.ServiceAccountID)})
	if err != nil {
		return sites.CustomReport{}, reportErr("create report", err, sites.ErrReportNotFound, sites.ErrInvalidReport)
	}
	return customReport(row)
}

// UpdateCustomReport validates r and replaces its name, description, definition and visibility.
func (db *DB) UpdateCustomReport(ctx context.Context, r sites.CustomReport) (sites.CustomReport, error) {
	if err := r.Validate(); err != nil {
		return sites.CustomReport{}, err
	}
	oid, err := dbID(r.OrgID)
	if err != nil {
		return sites.CustomReport{}, sites.ErrReportNotFound
	}
	def, err := json.Marshal(r.Definition)
	if err != nil {
		return sites.CustomReport{}, err
	}
	row, err := db.q.UpdateCustomReport(ctx, pgdb.UpdateCustomReportParams{OrgID: oid, ID: r.ID, Name: r.Name,
		Description: r.Description, Definition: def, Visibility: r.Visibility})
	if err != nil {
		return sites.CustomReport{}, reportErr("update report", err, sites.ErrReportNotFound, sites.ErrInvalidReport)
	}
	return customReport(row)
}

// DeleteCustomReport deletes a saved report of the org, or returns sites.ErrReportNotFound.
func (db *DB) DeleteCustomReport(ctx context.Context, orgID uint32, id int64) error {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.ErrReportNotFound
	}
	n, err := db.q.DeleteCustomReport(ctx, pgdb.DeleteCustomReportParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete report: %w", err)
	}
	if n == 0 {
		return sites.ErrReportNotFound
	}
	return nil
}

func customReport(r pgdb.CustomReport) (sites.CustomReport, error) {
	cr := sites.CustomReport{ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Name: r.Name, Description: r.Description,
		Visibility: r.Visibility, Owner: sites.Owner{UserID: r.CreatedByUserID.Int64, ServiceAccountID: r.CreatedByServiceAccountID.Int64},
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if err := json.Unmarshal(r.Definition, &cr.Definition); err != nil {
		return cr, fmt.Errorf("report %d: definition: %w", r.ID, err)
	}
	return cr, nil
}

// ListAnnotations returns the annotations of siteIDs (one org) overlapping [from, to] that are shared or owned by o,
// oldest first, at most 500.
func (db *DB) ListAnnotations(ctx context.Context, orgID uint32, siteIDs []uint32, from, to string, o sites.Owner) ([]sites.Annotation, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	f, err1 := time.Parse(time.DateOnly, from)
	t, err2 := time.Parse(time.DateOnly, to)
	if err := errors.Join(err1, err2); err != nil {
		return nil, fmt.Errorf("%w: from and to must be YYYY-MM-DD", sites.ErrInvalidAnnotation)
	}
	in := make([]int32, 0, len(siteIDs))
	for _, id := range siteIDs {
		if sid, err := dbID(id); err == nil {
			in = append(in, sid)
		}
	}
	rows, err := db.q.ListAnnotations(ctx, pgdb.ListAnnotationsParams{OrgID: oid, SiteIds: in, FromDay: pgtype.Date{Time: f, Valid: true},
		ToDay: t, UserID: id8(o.UserID), ServiceAccountID: id8(o.ServiceAccountID)})
	if err != nil {
		return nil, fmt.Errorf("list annotations: %w", err)
	}
	out := make([]sites.Annotation, len(rows))
	for i, r := range rows {
		out[i] = annotation(pgdb.GetAnnotationRow(r))
	}
	return out, nil
}

// GetAnnotation returns an annotation of org orgID, or sites.ErrAnnotationNotFound.
func (db *DB) GetAnnotation(ctx context.Context, orgID uint32, id int64) (sites.Annotation, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.Annotation{}, sites.ErrAnnotationNotFound
	}
	r, err := db.q.GetAnnotation(ctx, pgdb.GetAnnotationParams{ID: id, OrgID: oid})
	if err != nil {
		return sites.Annotation{}, reportErr("get annotation", err, sites.ErrAnnotationNotFound, sites.ErrInvalidAnnotation)
	}
	return annotation(r), nil
}

// CreateAnnotation validates a and stores it; sites.ErrAnnotationNotFound if a.SiteID is not a site of a.OrgID.
func (db *DB) CreateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error) {
	if err := a.Validate(); err != nil {
		return sites.Annotation{}, err
	}
	oid, sid, err := ids(a.OrgID, a.SiteID)
	if err != nil {
		return sites.Annotation{}, sites.ErrAnnotationNotFound
	}
	day, end := annotationDays(a)
	id, err := db.q.CreateAnnotation(ctx, pgdb.CreateAnnotationParams{OrgID: oid, SiteID: sid, Day: day, EndDay: end, Note: a.Note,
		Visibility: a.Visibility, UserID: id8(a.Owner.UserID), ServiceAccountID: id8(a.Owner.ServiceAccountID)})
	if err != nil {
		return sites.Annotation{}, reportErr("create annotation", err, sites.ErrAnnotationNotFound, sites.ErrInvalidAnnotation)
	}
	return db.GetAnnotation(ctx, a.OrgID, id)
}

// UpdateAnnotation validates a and replaces its days, note and visibility.
func (db *DB) UpdateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error) {
	if err := a.Validate(); err != nil {
		return sites.Annotation{}, err
	}
	oid, err := dbID(a.OrgID)
	if err != nil {
		return sites.Annotation{}, sites.ErrAnnotationNotFound
	}
	day, end := annotationDays(a)
	n, err := db.q.UpdateAnnotation(ctx, pgdb.UpdateAnnotationParams{OrgID: oid, ID: a.ID, Day: day, EndDay: end, Note: a.Note, Visibility: a.Visibility})
	if err != nil {
		return sites.Annotation{}, reportErr("update annotation", err, sites.ErrAnnotationNotFound, sites.ErrInvalidAnnotation)
	}
	if n == 0 {
		return sites.Annotation{}, sites.ErrAnnotationNotFound
	}
	return db.GetAnnotation(ctx, a.OrgID, a.ID)
}

// DeleteAnnotation deletes an annotation of the org, or returns sites.ErrAnnotationNotFound.
func (db *DB) DeleteAnnotation(ctx context.Context, orgID uint32, id int64) error {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.ErrAnnotationNotFound
	}
	n, err := db.q.DeleteAnnotation(ctx, pgdb.DeleteAnnotationParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete annotation: %w", err)
	}
	if n == 0 {
		return sites.ErrAnnotationNotFound
	}
	return nil
}

// annotationDays parses the validated days of a.
func annotationDays(a sites.Annotation) (time.Time, pgtype.Date) {
	day, _ := time.Parse(time.DateOnly, a.Day)
	end, err := time.Parse(time.DateOnly, a.EndDay)
	return day, pgtype.Date{Time: end, Valid: err == nil}
}

func annotation(r pgdb.GetAnnotationRow) sites.Annotation {
	a := sites.Annotation{ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Day: r.Day.Format(time.DateOnly), Note: r.Note,
		Visibility: r.Visibility, Author: r.Author, Owner: sites.Owner{UserID: r.CreatedByUserID.Int64, ServiceAccountID: r.CreatedByServiceAccountID.Int64},
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	if r.EndDay.Valid {
		a.EndDay = r.EndDay.Time.Format(time.DateOnly)
	}
	return a
}

// Groups returns the groups of an org with their members (the automatic group's resolved).
func (db *DB) Groups(ctx context.Context, orgID uint32) (map[uint32][]uint32, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.GroupsByOrg(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list groups: %w", err)
	}
	out := make(map[uint32][]uint32, len(rows))
	for _, r := range rows {
		out[uint32(r.ID)] = members(r.Members)
	}
	return out, nil
}

// GroupsByIDs returns the groups among ids with their members; websites, apps and unknown ids are left out.
func (db *DB) GroupsByIDs(ctx context.Context, siteIDs []uint32) (map[uint32][]uint32, error) {
	in := make([]int32, 0, len(siteIDs))
	for _, id := range siteIDs {
		if sid, err := dbID(id); err == nil {
			in = append(in, sid)
		}
	}
	rows, err := db.q.GroupsByIDs(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("groups by ids: %w", err)
	}
	out := make(map[uint32][]uint32, len(rows))
	for _, r := range rows {
		out[uint32(r.ID)] = members(r.Members)
	}
	return out, nil
}

// ListTrackedSitesWithPrivacy is ListSitesWithPrivacy without groups: the collector's registry, so events for a
// group id are rejected like those for an unknown site.
func (db *DB) ListTrackedSitesWithPrivacy(ctx context.Context) ([]sites.Site, error) {
	list, err := db.ListSitesWithPrivacy(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(s sites.Site) bool { return s.Kind == sites.KindGroup }), nil
}

// CreateGroup stores a group of s.OrgID (name, timezone, currency, features of s) over members, all websites and apps
// of that org; any other member is sites.ErrInvalidGroup.
func (db *DB) CreateGroup(ctx context.Context, s sites.Site, memberIDs []uint32) (uint32, error) {
	oid, err := dbID(s.OrgID)
	if err != nil {
		return 0, sites.ErrInvalidGroup
	}
	var id int32
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		if id, err = q.CreateGroupSite(ctx, pgdb.CreateGroupSiteParams{OrgID: oid, Name: s.Name, Timezone: s.Timezone, Currency: s.Currency, Features: s.FeatureList()}); err != nil {
			return groupErr(err)
		}
		return setMembers(ctx, q, oid, id, memberIDs)
	})
	return uint32(id), err
}

// UpdateGroup replaces name, timezone, currency, features and members of group s.ID in s.OrgID. The automatic group
// (all) keeps its name and resolves its members itself: memberIDs is ignored for it.
func (db *DB) UpdateGroup(ctx context.Context, s sites.Site, memberIDs []uint32) error {
	oid, sid, err := ids(s.OrgID, s.ID)
	if err != nil {
		return sites.ErrInvalidGroup
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		n, err := q.UpdateGroupSite(ctx, pgdb.UpdateGroupSiteParams{OrgID: oid, ID: sid, Name: s.Name, Timezone: s.Timezone, Currency: s.Currency, Features: s.FeatureList()})
		if err != nil {
			return groupErr(err)
		}
		if n == 0 {
			return fmt.Errorf("%w: not a group of this organization", sites.ErrInvalidGroup)
		}
		if s.All {
			return nil
		}
		if err := q.ClearGroupMembers(ctx, pgdb.ClearGroupMembersParams{OrgID: oid, GroupID: sid}); err != nil {
			return err
		}
		return setMembers(ctx, q, oid, sid, memberIDs)
	})
}

func setMembers(ctx context.Context, q *pgdb.Queries, orgID, groupID int32, memberIDs []uint32) error {
	in := make([]int32, 0, len(memberIDs))
	for _, id := range memberIDs {
		sid, err := dbID(id)
		if err != nil || slices.Contains(in, sid) {
			return fmt.Errorf("%w: site %d is not a site of this organization (or listed twice)", sites.ErrInvalidGroup, id)
		}
		in = append(in, sid)
	}
	n, err := q.AddGroupMembers(ctx, pgdb.AddGroupMembersParams{OrgID: orgID, GroupID: groupID, SiteIds: in})
	if err != nil {
		return groupErr(err)
	}
	if int(n) != len(in) {
		return fmt.Errorf("%w: every member must be a website or app (not a group) of this organization", sites.ErrInvalidGroup)
	}
	return nil
}

func groupErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23514" || pgErr.Code == "23503") {
		return fmt.Errorf("%w: %s", sites.ErrInvalidGroup, pgErr.ConstraintName)
	}
	return err
}

func members(m []int32) []uint32 {
	out := make([]uint32, len(m))
	for i, id := range m {
		out[i] = uint32(id)
	}
	return out
}

// reportErr maps no rows and a foreign key violation (site of another org) to notFound and a check violation to invalid.
func reportErr(op string, err, notFound, invalid error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgErr) && pgErr.Code == "23503":
		return notFound
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", invalid, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}
