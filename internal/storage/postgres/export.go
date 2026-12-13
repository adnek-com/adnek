package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/export"
)

// Raw data export (migration 00086): the org's bucket and the per-day runs. Plain pgx: small, fixed queries.

const exportDestCols = `org_id, enabled, endpoint, bucket, prefix, region, access_key_id, secret_sealed, visitor_ids, created_at, updated_at`

func scanExportDest(row pgx.Row) (export.Destination, error) {
	var (
		d   export.Destination
		oid int32
	)
	err := row.Scan(&oid, &d.Enabled, &d.Endpoint, &d.Bucket, &d.Prefix, &d.Region, &d.AccessKeyID, &d.SecretSealed,
		&d.VisitorIDs, &d.CreatedAt, &d.UpdatedAt)
	d.OrgID = uint32(oid)
	return d, err
}

// ExportDestination returns the bucket of org orgID, or export.ErrNotConfigured.
func (db *DB) ExportDestination(ctx context.Context, orgID uint32) (export.Destination, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return export.Destination{}, export.ErrNotConfigured
	}
	d, err := scanExportDest(db.Pool.QueryRow(ctx, "SELECT "+exportDestCols+" FROM export_destinations WHERE org_id = $1", oid))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, export.ErrNotConfigured
	}
	if err != nil {
		return d, fmt.Errorf("export destination: %w", err)
	}
	return d, nil
}

// SaveExportDestination creates or replaces the org's bucket; an empty SecretSealed keeps the stored secret.
func (db *DB) SaveExportDestination(ctx context.Context, d export.Destination) (export.Destination, error) {
	oid, err := dbID(d.OrgID)
	if err != nil {
		return export.Destination{}, err
	}
	var secret []byte
	if len(d.SecretSealed) > 0 {
		secret = d.SecretSealed
	}
	out, err := scanExportDest(db.Pool.QueryRow(ctx, `INSERT INTO export_destinations
 (org_id, enabled, endpoint, bucket, prefix, region, access_key_id, secret_sealed, visitor_ids)
 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
 ON CONFLICT (org_id) DO UPDATE SET enabled = EXCLUDED.enabled, endpoint = EXCLUDED.endpoint, bucket = EXCLUDED.bucket,
 prefix = EXCLUDED.prefix, region = EXCLUDED.region, access_key_id = EXCLUDED.access_key_id,
 secret_sealed = COALESCE($8, export_destinations.secret_sealed), visitor_ids = EXCLUDED.visitor_ids, updated_at = now()
 RETURNING `+exportDestCols, oid, d.Enabled, d.Endpoint, d.Bucket, d.Prefix, d.Region, d.AccessKeyID, secret, d.VisitorIDs))
	if err != nil {
		return out, fmt.Errorf("save export destination: %w", err)
	}
	return out, nil
}

// DeleteExportDestination removes the org's bucket and its runs, or answers export.ErrNotConfigured.
func (db *DB) DeleteExportDestination(ctx context.Context, orgID uint32) error {
	oid, err := dbID(orgID)
	if err != nil {
		return export.ErrNotConfigured
	}
	tag, err := db.Pool.Exec(ctx, "DELETE FROM export_destinations WHERE org_id = $1", oid)
	if err != nil {
		return fmt.Errorf("delete export destination: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return export.ErrNotConfigured
	}
	if _, err := db.Pool.Exec(ctx, "DELETE FROM export_runs WHERE org_id = $1", oid); err != nil {
		return fmt.Errorf("delete export runs: %w", err)
	}
	return nil
}

// ExportDestinations lists the enabled buckets of every org (the export job, system scope).
func (db *DB) ExportDestinations(ctx context.Context) ([]export.Destination, error) {
	rows, err := db.Pool.Query(ctx, "SELECT "+exportDestCols+" FROM export_destinations WHERE enabled ORDER BY org_id")
	if err != nil {
		return nil, fmt.Errorf("export destinations: %w", err)
	}
	defer rows.Close()
	var out []export.Destination
	for rows.Next() {
		d, err := scanExportDest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ExportRuns lists the runs of org orgID for days since since, newest day first.
func (db *DB) ExportRuns(ctx context.Context, orgID uint32, since time.Time) ([]export.Run, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, nil
	}
	rows, err := db.Pool.Query(ctx, `SELECT org_id, site_id, day, ok, attempts, events, visits, error, finished_at
 FROM export_runs WHERE org_id = $1 AND day >= $2 ORDER BY day DESC, site_id`, oid, since.Format(time.DateOnly))
	if err != nil {
		return nil, fmt.Errorf("export runs: %w", err)
	}
	defer rows.Close()
	var out []export.Run
	for rows.Next() {
		var (
			r        export.Run
			org, sid int32
		)
		if err := rows.Scan(&org, &sid, &r.Day, &r.OK, &r.Attempts, &r.Events, &r.Visits, &r.Error, &r.FinishedAt); err != nil {
			return nil, err
		}
		r.OrgID, r.SiteID, r.Day = uint32(org), uint32(sid), r.Day.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// SaveExportRun records the outcome of one site and day; a retried day counts its attempts.
func (db *DB) SaveExportRun(ctx context.Context, r export.Run) error {
	oid, err := dbID(r.OrgID)
	if err != nil {
		return err
	}
	sid, err := dbID(r.SiteID)
	if err != nil {
		return err
	}
	_, err = db.Pool.Exec(ctx, `INSERT INTO export_runs (org_id, site_id, day, ok, events, visits, error)
 VALUES ($1, $2, $3, $4, $5, $6, $7)
 ON CONFLICT (site_id, day) DO UPDATE SET ok = EXCLUDED.ok, attempts = export_runs.attempts + 1, events = EXCLUDED.events,
 visits = EXCLUDED.visits, error = EXCLUDED.error, finished_at = now()`,
		oid, sid, r.Day.Format(time.DateOnly), r.OK, r.Events, r.Visits, r.Error)
	if err != nil {
		return fmt.Errorf("save export run: %w", err)
	}
	return nil
}

// PruneExportRuns deletes runs of days before before (the export job, system scope).
func (db *DB) PruneExportRuns(ctx context.Context, before time.Time) error {
	_, err := db.Pool.Exec(ctx, "DELETE FROM export_runs WHERE day < $1", before.Format(time.DateOnly))
	return err
}
