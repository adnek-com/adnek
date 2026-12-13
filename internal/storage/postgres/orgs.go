package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// Organization management (POST/PATCH/DELETE /api/v1/orgs, api.OrgStore).

// CreateOrgWithOwner creates an org and makes userID its owner in one transaction.
func (db *DB) CreateOrgWithOwner(ctx context.Context, name string, userID int64) (uint32, error) {
	var id int32
	err := pgx.BeginFunc(ctx, db.Pool, func(tx pgx.Tx) error {
		q := db.q.WithTx(tx)
		o, err := q.CreateOrg(ctx, name)
		if err != nil {
			return fmt.Errorf("create org: %w", err)
		}
		id = o.ID
		if err := scopeTx(ctx, tx, strconv.Itoa(int(o.ID))); err != nil { // the new org (row-level security)
			return err
		}
		err = q.AddMembership(ctx, pgdb.AddMembershipParams{OrgID: o.ID, UserID: userID, Role: string(authz.RoleOwner), CreatedBy: pgtype.Int8{Int64: userID, Valid: true}})
		if err != nil {
			return fmt.Errorf("add owner: %w", err)
		}
		return nil
	})
	return uint32(id), err
}

// RenameOrg changes an org's name; ErrNotFound if it does not exist.
func (db *DB) RenameOrg(ctx context.Context, orgID uint32, name string) error {
	oid, err := dbID(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.RenameOrg(ctx, pgdb.RenameOrgParams{ID: oid, Name: name})
	if err != nil {
		return fmt.Errorf("rename org: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteOrg deletes an org with everything that references it (sites, goals, privacy settings, memberships,
// site grants, invitations, service accounts, tokens, OAuth grants, policies, segments); ErrNotFound if it does
// not exist. Audit events stay (no foreign key). Events in ClickHouse are the caller's job.
func (db *DB) DeleteOrg(ctx context.Context, orgID uint32) error {
	oid, err := dbID(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.DeleteOrg(ctx, oid)
	if err != nil {
		return fmt.Errorf("delete org: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// OrgDefaultProfile returns the site type new sites of the org start as; ErrNotFound if
// the org does not exist.
func (db *DB) OrgDefaultProfile(ctx context.Context, orgID uint32) (string, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return "", err
	}
	p, err := db.q.GetOrgDefaultProfile(ctx, oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get org default profile: %w", err)
	}
	return p, nil
}

// SetOrgDefaultProfile changes the site type new sites of the org start as; ErrNotFound if the org does not exist.
func (db *DB) SetOrgDefaultProfile(ctx context.Context, orgID uint32, profile string) error {
	oid, err := dbID(orgID)
	if err != nil {
		return err
	}
	n, err := db.q.SetOrgDefaultProfile(ctx, pgdb.SetOrgDefaultProfileParams{ID: oid, DefaultSiteProfile: profile})
	if err != nil {
		return fmt.Errorf("set org default profile: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
