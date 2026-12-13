package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/sites"
)

// Site groups (migration 00032). Plain pgx: small, fixed queries.

const groupSelect = `SELECT g.id, g.org_id, g.name, g.share_cookieless, g.share_consented, g.share_user_ids,
 g.controller_confirmed_at, g.controller_confirmed_by, g.created_at,
 coalesce(array_agg(m.site_id ORDER BY m.site_id) FILTER (WHERE m.site_id IS NOT NULL), '{}'),
 coalesce(array_agg(s.domain ORDER BY m.site_id) FILTER (WHERE s.domain <> ''), '{}'),
 coalesce((SELECT array_agg(DISTINCT h) FROM site_group_members m2 JOIN sites s2 ON s2.id = m2.site_id,
   unnest(s2.allowed_hosts) AS h WHERE m2.group_id = g.id), '{}')
FROM site_groups g LEFT JOIN site_group_members m ON m.group_id = g.id LEFT JOIN sites s ON s.id = m.site_id`

func scanGroups(rows pgx.Rows) ([]sites.Group, error) {
	defer rows.Close()
	out := []sites.Group{}
	for rows.Next() {
		var (
			g              sites.Group
			id, org        int32
			members        []int32
			domains, hosts []string
		)
		if err := rows.Scan(&id, &org, &g.Name, &g.Sharing.Cookieless, &g.Sharing.Consented, &g.Sharing.UserIDs,
			&g.ConfirmedAt, &g.ConfirmedBy, &g.CreatedAt, &members, &domains, &hosts); err != nil {
			return nil, fmt.Errorf("scan site group: %w", err)
		}
		g.ID, g.OrgID = uint32(id), uint32(org)
		g.SiteIDs = make([]uint32, len(members))
		for i, m := range members {
			g.SiteIDs[i] = uint32(m)
		}
		g.Hosts = []string{}
		for _, h := range slices.Concat(domains, hosts) {
			if !slices.Contains(g.Hosts, h) {
				g.Hosts = append(g.Hosts, h)
			}
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list site groups: %w", err)
	}
	return out, nil
}

// ListGroups returns the site groups of an org by name; orgID 0 returns the groups of every org (the registry).
func (db *DB) ListGroups(ctx context.Context, orgID uint32) ([]sites.Group, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.Pool.Query(ctx, groupSelect+` WHERE $1 = 0 OR g.org_id = $1 GROUP BY g.id ORDER BY lower(g.name), g.id`, oid)
	if err != nil {
		return nil, fmt.Errorf("list site groups: %w", err)
	}
	return scanGroups(rows)
}

// GetGroup returns site group id of org orgID, or sites.ErrGroupNotFound.
func (db *DB) GetGroup(ctx context.Context, orgID, id uint32) (sites.Group, error) {
	oid, gid, err := ids(orgID, id)
	if err != nil {
		return sites.Group{}, sites.ErrGroupNotFound
	}
	rows, err := db.Pool.Query(ctx, groupSelect+` WHERE g.org_id = $1 AND g.id = $2 GROUP BY g.id`, oid, gid)
	if err != nil {
		return sites.Group{}, fmt.Errorf("get site group: %w", err)
	}
	list, err := scanGroups(rows)
	if err != nil {
		return sites.Group{}, err
	}
	if len(list) == 0 {
		return sites.Group{}, sites.ErrGroupNotFound
	}
	return list[0], nil
}

// CreateGroup stores a new group of g.OrgID with its members and the controller confirmation of userID (0: none,
// a service account). Errors: sites.ErrGroupConflict (a member is in another group, or the name is taken),
// sites.ErrInvalidGroup (a member is no site of the org).
func (db *DB) CreateGroup(ctx context.Context, g sites.Group, userID int64) (uint32, error) {
	oid, err := dbID(g.OrgID)
	if err != nil {
		return 0, sites.ErrInvalidGroup
	}
	var id int32
	err = pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO site_groups (org_id, name, share_cookieless, share_consented, share_user_ids,
 controller_confirmed_at, controller_confirmed_by) VALUES ($1, $2, $3, $4, $5, now(), $6) RETURNING id`,
			oid, g.Name, g.Sharing.Cookieless, g.Sharing.Consented, g.Sharing.UserIDs, confirmer(userID)).Scan(&id); err != nil {
			return groupErr(err)
		}
		return setGroupMembers(ctx, tx, oid, id, g.SiteIDs)
	})
	return uint32(id), err
}

// UpdateGroup replaces name, sharing and members of group g.ID in g.OrgID; confirm renews the controller
// confirmation (by userID). Errors as CreateGroup, plus sites.ErrGroupNotFound.
func (db *DB) UpdateGroup(ctx context.Context, g sites.Group, confirm bool, userID int64) error {
	oid, gid, err := ids(g.OrgID, g.ID)
	if err != nil {
		return sites.ErrGroupNotFound
	}
	return pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE site_groups SET name = $3, share_cookieless = $4, share_consented = $5, share_user_ids = $6,
 controller_confirmed_at = CASE WHEN $7 THEN now() ELSE controller_confirmed_at END,
 controller_confirmed_by = CASE WHEN $7 THEN $8 ELSE controller_confirmed_by END
 WHERE org_id = $1 AND id = $2`, oid, gid, g.Name, g.Sharing.Cookieless, g.Sharing.Consented, g.Sharing.UserIDs, confirm, confirmer(userID))
		if err != nil {
			return groupErr(err)
		}
		if tag.RowsAffected() == 0 {
			return sites.ErrGroupNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM site_group_members WHERE group_id = $1`, gid); err != nil {
			return fmt.Errorf("update site group: %w", err)
		}
		return setGroupMembers(ctx, tx, oid, gid, g.SiteIDs)
	})
}

// DeleteGroup removes group id of org orgID (members leave it; stored data keeps its ids), or sites.ErrGroupNotFound.
func (db *DB) DeleteGroup(ctx context.Context, orgID, id uint32) error {
	oid, gid, err := ids(orgID, id)
	if err != nil {
		return sites.ErrGroupNotFound
	}
	tag, err := db.Pool.Exec(ctx, `DELETE FROM site_groups WHERE org_id = $1 AND id = $2`, oid, gid)
	if err != nil {
		return fmt.Errorf("delete site group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return sites.ErrGroupNotFound
	}
	return nil
}

// ListRegistrySites is ListTrackedSitesWithPrivacy with each member's site group attached (sites.AttachGroups):
// the collector's registry, so identity sharing follows group changes within the refresh interval.
func (db *DB) ListRegistrySites(ctx context.Context) ([]sites.Site, error) {
	list, err := db.ListTrackedSitesWithPrivacy(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := db.ListGroups(ctx, 0)
	if err != nil {
		return nil, err
	}
	sites.AttachGroups(list, groups)
	return list, nil
}

func setGroupMembers(ctx context.Context, tx pgx.Tx, orgID, groupID int32, members []uint32) error {
	for _, m := range members {
		sid, err := dbID(m)
		if err != nil {
			return sites.ErrInvalidGroup
		}
		// Roll-ups are no members: they are never tracked.
		tag, err := tx.Exec(ctx, `INSERT INTO site_group_members (site_id, org_id, group_id)
 SELECT id, org_id, $3 FROM sites WHERE id = $1 AND org_id = $2 AND kind <> 'group'`, sid, orgID, groupID)
		if err != nil {
			return groupErr(err)
		}
		if tag.RowsAffected() == 0 {
			return sites.ErrInvalidGroup
		}
	}
	return nil
}

func confirmer(userID int64) *int64 {
	if userID == 0 {
		return nil
	}
	return &userID
}

func groupErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // a member in another group (primary key) or a taken name
			return sites.ErrGroupConflict
		case "23503", "23514":
			return sites.ErrInvalidGroup
		}
	}
	return fmt.Errorf("site group: %w", err)
}

// MaxSiteGroupID returns the highest site group id ever issued (0 before the first group), deleted groups included:
// GDPR searches by user id try the hash of every group a site may have been in (SEC-07).
func (db *DB) MaxSiteGroupID(ctx context.Context) (uint32, error) {
	var n int64
	err := db.Pool.QueryRow(ctx,
		`SELECT coalesce(pg_sequence_last_value(pg_get_serial_sequence('site_groups', 'id')), 0)`).Scan(&n)
	return uint32(n), err
}
