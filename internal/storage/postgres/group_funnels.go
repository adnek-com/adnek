package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/sites"
)

// Saved cross-site funnels of site groups (migration 00045). Plain pgx, like groups.go. The caller validates the
// steps against the group (semantic.CheckGroupFunnel); the table's CHECKs are the backstop.

const groupFunnelCols = `id, org_id, group_id, name, steps, window_days, created_at, updated_at`

func scanGroupFunnel(row pgx.Row) (sites.GroupFunnel, error) {
	var (
		f          sites.GroupFunnel
		org, group int32
		window     int16
		steps      []byte
	)
	if err := row.Scan(&f.ID, &org, &group, &f.Name, &steps, &window, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return f, err
	}
	f.OrgID, f.GroupID, f.WindowDays = uint32(org), uint32(group), int(window)
	if err := json.Unmarshal(steps, &f.Steps); err != nil {
		return f, fmt.Errorf("group funnel %d steps: %w", f.ID, err)
	}
	return f, nil
}

// ListGroupFunnels returns the funnels of group groupID of org orgID by name.
func (db *DB) ListGroupFunnels(ctx context.Context, orgID, groupID uint32) ([]sites.GroupFunnel, error) {
	oid, gid, err := ids(orgID, groupID)
	if err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, `SELECT `+groupFunnelCols+` FROM group_funnels WHERE org_id = $1 AND group_id = $2 ORDER BY name, id`, oid, gid)
	if err != nil {
		return nil, fmt.Errorf("list group funnels: %w", err)
	}
	defer rows.Close()
	out := []sites.GroupFunnel{}
	for rows.Next() {
		f, err := scanGroupFunnel(rows)
		if err != nil {
			return nil, fmt.Errorf("list group funnels: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// GetGroupFunnel returns one funnel of a group, or sites.ErrFunnelNotFound.
func (db *DB) GetGroupFunnel(ctx context.Context, orgID, groupID uint32, id int64) (sites.GroupFunnel, error) {
	oid, gid, err := ids(orgID, groupID)
	if err != nil {
		return sites.GroupFunnel{}, sites.ErrFunnelNotFound
	}
	f, err := scanGroupFunnel(db.Pool.QueryRow(ctx, `SELECT `+groupFunnelCols+` FROM group_funnels
 WHERE org_id = $1 AND group_id = $2 AND id = $3`, oid, gid, id))
	if err != nil {
		return f, funnelErr("get group funnel", err)
	}
	return f, nil
}

// CreateGroupFunnel stores f for group f.GroupID of org f.OrgID. Errors: sites.ErrFunnelNotFound (no such group),
// sites.ErrFunnelExists (the name is taken in the group), sites.ErrInvalidFunnel (a CHECK failed).
func (db *DB) CreateGroupFunnel(ctx context.Context, f sites.GroupFunnel) (sites.GroupFunnel, error) {
	oid, gid, err := ids(f.OrgID, f.GroupID)
	if err != nil {
		return sites.GroupFunnel{}, sites.ErrFunnelNotFound
	}
	steps, err := json.Marshal(f.Steps)
	if err != nil {
		return sites.GroupFunnel{}, err
	}
	out, err := scanGroupFunnel(db.Pool.QueryRow(ctx, `INSERT INTO group_funnels (org_id, group_id, name, steps, window_days)
 VALUES ($1, $2, $3, $4, $5) RETURNING `+groupFunnelCols, oid, gid, f.Name, steps, f.WindowDays))
	if err != nil {
		return out, funnelErr("create group funnel", err)
	}
	return out, nil
}

// UpdateGroupFunnel replaces name, steps and window of funnel f.ID of group f.GroupID (errors as CreateGroupFunnel).
func (db *DB) UpdateGroupFunnel(ctx context.Context, f sites.GroupFunnel) (sites.GroupFunnel, error) {
	oid, gid, err := ids(f.OrgID, f.GroupID)
	if err != nil {
		return sites.GroupFunnel{}, sites.ErrFunnelNotFound
	}
	steps, err := json.Marshal(f.Steps)
	if err != nil {
		return sites.GroupFunnel{}, err
	}
	out, err := scanGroupFunnel(db.Pool.QueryRow(ctx, `UPDATE group_funnels SET name = $4, steps = $5, window_days = $6, updated_at = now()
 WHERE org_id = $1 AND group_id = $2 AND id = $3 RETURNING `+groupFunnelCols, oid, gid, f.ID, f.Name, steps, f.WindowDays))
	if err != nil {
		return out, funnelErr("update group funnel", err)
	}
	return out, nil
}

// DeleteGroupFunnel deletes a funnel of a group, or returns sites.ErrFunnelNotFound.
func (db *DB) DeleteGroupFunnel(ctx context.Context, orgID, groupID uint32, id int64) error {
	oid, gid, err := ids(orgID, groupID)
	if err != nil {
		return sites.ErrFunnelNotFound
	}
	tag, err := db.Pool.Exec(ctx, `DELETE FROM group_funnels WHERE org_id = $1 AND group_id = $2 AND id = $3`, oid, gid, id)
	if err != nil {
		return fmt.Errorf("delete group funnel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return sites.ErrFunnelNotFound
	}
	return nil
}
