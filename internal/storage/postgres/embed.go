package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// Embed profiles (embed_profiles, migration 00116). The checks of iam.EmbedProfile.Validate are repeated as table
// constraints, so no code path stores a profile with an untrusted dimension or the visitor class.

// embedCols ends with the profile's sites in the trash or gone (iam.EmbedProfile.Trashed).
const embedCols = `id, org_id, name, site_ids, filter_dimension, tools, classes, ttl_minutes, quota_per_min, enabled,
	COALESCE(created_by, 0), created_at, updated_at, last_used_at,
	ARRAY(SELECT s FROM unnest(site_ids) AS s WHERE NOT EXISTS (SELECT 1 FROM sites WHERE sites.id = s AND sites.deleted_at IS NULL))`

func scanEmbedProfile(row pgx.Row) (iam.EmbedProfile, error) {
	var p iam.EmbedProfile
	var org int32
	var siteIDs, trashed []int32
	err := row.Scan(&p.ID, &org, &p.Name, &siteIDs, &p.FilterDimension, &p.Tools, &p.Classes, &p.TTLMinutes, &p.QuotaPerMin,
		&p.Enabled, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt, &p.LastUsedAt, &trashed)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, iam.ErrNotFound
	}
	p.OrgID = uint32(org)
	for _, id := range siteIDs {
		p.SiteIDs = append(p.SiteIDs, uint32(id))
	}
	for _, id := range trashed {
		p.Trashed = append(p.Trashed, uint32(id))
	}
	return p, err
}

func int32s(ids []uint32) []int32 {
	out := make([]int32, len(ids))
	for i, id := range ids {
		out[i] = int32(id)
	}
	return out
}

// EmbedProfile returns profile id of org (iam.ErrNotFound for unknown ids and other orgs).
func (db *DB) EmbedProfile(ctx context.Context, orgID uint32, id int64) (iam.EmbedProfile, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return iam.EmbedProfile{}, err
	}
	return scanEmbedProfile(db.Pool.QueryRow(authz.WithTenant(ctx, orgID),
		`SELECT `+embedCols+` FROM embed_profiles WHERE org_id = $1 AND id = $2`, oid, id))
}

// ListEmbedProfiles lists org's profiles, oldest first.
func (db *DB) ListEmbedProfiles(ctx context.Context, orgID uint32) ([]iam.EmbedProfile, error) {
	oid, err := orgID32(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(authz.WithTenant(ctx, orgID), `SELECT `+embedCols+` FROM embed_profiles WHERE org_id = $1 ORDER BY id`, oid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []iam.EmbedProfile{}
	for rows.Next() {
		p, err := scanEmbedProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// CreateEmbedProfile stores a validated profile and returns it with its id.
func (db *DB) CreateEmbedProfile(ctx context.Context, p iam.EmbedProfile) (iam.EmbedProfile, error) {
	oid, err := orgID32(p.OrgID)
	if err != nil {
		return p, err
	}
	var by *int64
	if p.CreatedBy != 0 {
		by = &p.CreatedBy
	}
	return scanEmbedProfile(db.Pool.QueryRow(authz.WithTenant(ctx, p.OrgID), `INSERT INTO embed_profiles
	(org_id, name, site_ids, filter_dimension, tools, classes, ttl_minutes, quota_per_min, enabled, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+embedCols,
		oid, p.Name, int32s(p.SiteIDs), p.FilterDimension, p.Tools, p.Classes, p.TTLMinutes, p.QuotaPerMin, p.Enabled, by))
}

// UpdateEmbedProfile replaces the settings of profile p.ID of p.OrgID (iam.ErrNotFound if there is none).
func (db *DB) UpdateEmbedProfile(ctx context.Context, p iam.EmbedProfile) (iam.EmbedProfile, error) {
	oid, err := orgID32(p.OrgID)
	if err != nil {
		return p, err
	}
	return scanEmbedProfile(db.Pool.QueryRow(authz.WithTenant(ctx, p.OrgID), `UPDATE embed_profiles SET name = $3, site_ids = $4,
	filter_dimension = $5, tools = $6, classes = $7, ttl_minutes = $8, quota_per_min = $9, enabled = $10, updated_at = now()
WHERE org_id = $1 AND id = $2 RETURNING `+embedCols,
		oid, p.ID, p.Name, int32s(p.SiteIDs), p.FilterDimension, p.Tools, p.Classes, p.TTLMinutes, p.QuotaPerMin, p.Enabled))
}

// TrustedPropsSince is when this database was migrated to 00116_embed_profiles: from then on the collector accepts
// srv_ properties only with an ingest token, so events before it may carry ones a browser sent (iam.TrustedDimension).
func (db *DB) TrustedPropsSince(ctx context.Context) (time.Time, error) {
	var at time.Time // goose's own table, outside row-level security
	err := db.Pool.QueryRow(authz.WithTenant(ctx, authz.AllOrgs),
		`SELECT min(tstamp)::timestamptz FROM goose_db_version WHERE version_id = 116 AND is_applied`).Scan(&at)
	return at, err
}

// TouchEmbedProfile records a use of profile id of org (last_used_at), at most once a minute.
func (db *DB) TouchEmbedProfile(ctx context.Context, orgID uint32, id int64) error {
	oid, err := orgID32(orgID)
	if err != nil {
		return err
	}
	_, err = db.Pool.Exec(authz.WithTenant(ctx, orgID), `UPDATE embed_profiles SET last_used_at = now()
WHERE org_id = $1 AND id = $2 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, oid, id)
	return err
}

// KeyFirstSeen returns when a server first ran with the secret key of fingerprint (a keyed hash of it, 64 hex
// characters), recording now if none did before: the rotation time of embed tokens (iam.EmbedAuth).
func (db *DB) KeyFirstSeen(ctx context.Context, fingerprint string) (time.Time, error) {
	var at time.Time // instance data, outside row-level security
	err := db.Pool.QueryRow(authz.WithTenant(ctx, authz.AllOrgs), `INSERT INTO secret_keys (fingerprint) VALUES ($1)
ON CONFLICT (fingerprint) DO UPDATE SET fingerprint = EXCLUDED.fingerprint RETURNING first_seen_at`, fingerprint).Scan(&at)
	return at, err
}
