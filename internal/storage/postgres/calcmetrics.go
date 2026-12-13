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

// ListCalculatedMetrics returns the calculated metrics of an org by name.
func (db *DB) ListCalculatedMetrics(ctx context.Context, orgID uint32) ([]sites.CalculatedMetric, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListCalculatedMetrics(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list calculated metrics: %w", err)
	}
	out := make([]sites.CalculatedMetric, len(rows))
	for i, r := range rows {
		out[i] = calcMetric(r)
	}
	return out, nil
}

// GetCalculatedMetric returns one calculated metric of the org, or sites.ErrCalcNotFound.
func (db *DB) GetCalculatedMetric(ctx context.Context, orgID uint32, id int64) (sites.CalculatedMetric, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.CalculatedMetric{}, sites.ErrCalcNotFound
	}
	r, err := db.q.GetCalculatedMetric(ctx, pgdb.GetCalculatedMetricParams{OrgID: oid, ID: id})
	if err != nil {
		return sites.CalculatedMetric{}, calcErr("get calculated metric", err)
	}
	return calcMetric(r), nil
}

// CreateCalculatedMetric validates m and stores it for m.OrgID (errors: sites.ErrCalcExists, sites.ErrInvalidCalc).
func (db *DB) CreateCalculatedMetric(ctx context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	if err := m.Validate(); err != nil {
		return sites.CalculatedMetric{}, err
	}
	oid, err := dbID(m.OrgID)
	if err != nil {
		return sites.CalculatedMetric{}, sites.ErrCalcNotFound
	}
	r, err := db.q.CreateCalculatedMetric(ctx, pgdb.CreateCalculatedMetricParams{
		OrgID: oid, Name: m.Name, Op: m.Op, MetricA: m.MetricA, MetricB: m.MetricB, Format: m.Format,
	})
	if err != nil {
		return sites.CalculatedMetric{}, calcErr("create calculated metric", err)
	}
	return calcMetric(r), nil
}

// UpdateCalculatedMetric validates m and replaces calculated metric m.ID of m.OrgID (same errors, plus not found).
func (db *DB) UpdateCalculatedMetric(ctx context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	if err := m.Validate(); err != nil {
		return sites.CalculatedMetric{}, err
	}
	oid, err := dbID(m.OrgID)
	if err != nil {
		return sites.CalculatedMetric{}, sites.ErrCalcNotFound
	}
	r, err := db.q.UpdateCalculatedMetric(ctx, pgdb.UpdateCalculatedMetricParams{
		OrgID: oid, ID: m.ID, Name: m.Name, Op: m.Op, MetricA: m.MetricA, MetricB: m.MetricB, Format: m.Format,
	})
	if err != nil {
		return sites.CalculatedMetric{}, calcErr("update calculated metric", err)
	}
	return calcMetric(r), nil
}

// DeleteCalculatedMetric deletes a calculated metric, or returns sites.ErrCalcNotFound.
func (db *DB) DeleteCalculatedMetric(ctx context.Context, orgID uint32, id int64) error {
	oid, err := dbID(orgID)
	if err != nil {
		return sites.ErrCalcNotFound
	}
	n, err := db.q.DeleteCalculatedMetric(ctx, pgdb.DeleteCalculatedMetricParams{OrgID: oid, ID: id})
	if err != nil {
		return fmt.Errorf("delete calculated metric: %w", err)
	}
	if n == 0 {
		return sites.ErrCalcNotFound
	}
	return nil
}

func calcErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sites.ErrCalcNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return sites.ErrCalcExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidCalc, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func calcMetric(r pgdb.CalculatedMetric) sites.CalculatedMetric {
	return sites.CalculatedMetric{
		ID: r.ID, OrgID: uint32(r.OrgID), Name: r.Name, Op: r.Op, MetricA: r.MetricA, MetricB: r.MetricB,
		Format: r.Format, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
