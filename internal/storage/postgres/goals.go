package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ListGoalsByOrg returns all goals (archived included) of an org's sites.
func (db *DB) ListGoalsByOrg(ctx context.Context, orgID uint32) ([]sites.Goal, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListGoalsByOrg(ctx, oid)
	if err != nil {
		return nil, fmt.Errorf("list goals by org: %w", err)
	}
	return goals(rows)
}

// ListGoalsBySite returns the goals of one site of the org, active first, then by name.
func (db *DB) ListGoalsBySite(ctx context.Context, orgID, siteID uint32) ([]sites.Goal, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListGoalsBySite(ctx, pgdb.ListGoalsBySiteParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list goals by site: %w", err)
	}
	return goals(rows)
}

// GetGoal returns one goal, or sites.ErrGoalNotFound.
func (db *DB) GetGoal(ctx context.Context, orgID, siteID uint32, id int64) (sites.Goal, error) {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.Goal{}, sites.ErrGoalNotFound
	}
	r, err := db.q.GetGoal(ctx, pgdb.GetGoalParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return sites.Goal{}, goalErr("get goal", err)
	}
	return goal(r)
}

// CreateGoal validates g and stores it for g.SiteID in org orgID. Returns sites.ErrGoalNotFound if the
// site is not the org's, sites.ErrGoalExists for a duplicate name and sites.ErrInvalidGoal for bad fields.
func (db *DB) CreateGoal(ctx context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	if err := g.Validate(); err != nil {
		return sites.Goal{}, err
	}
	oid, sid, err := ids(orgID, g.SiteID)
	if err != nil {
		return sites.Goal{}, sites.ErrGoalNotFound
	}
	r, err := db.q.CreateGoal(ctx, pgdb.CreateGoalParams{
		OrgID: oid, SiteID: sid, Name: g.Name, MatchType: g.MatchType, MatchValue: g.MatchValue, Value: g.Value,
		Conditions: conditionsJSON(g.Conditions), ValueMode: g.ValueMode,
	})
	if err != nil {
		return sites.Goal{}, goalErr("create goal", err)
	}
	return goal(r)
}

// UpdateGoal validates g and replaces the stored goal g.ID of g.SiteID in org orgID (same errors as CreateGoal).
func (db *DB) UpdateGoal(ctx context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	if err := g.Validate(); err != nil {
		return sites.Goal{}, err
	}
	oid, sid, err := ids(orgID, g.SiteID)
	if err != nil {
		return sites.Goal{}, sites.ErrGoalNotFound
	}
	r, err := db.q.UpdateGoal(ctx, pgdb.UpdateGoalParams{
		OrgID: oid, SiteID: sid, ID: g.ID, Name: g.Name, MatchType: g.MatchType, MatchValue: g.MatchValue,
		Value: g.Value, Archived: g.Archived, Conditions: conditionsJSON(g.Conditions), ValueMode: g.ValueMode,
	})
	if err != nil {
		return sites.Goal{}, goalErr("update goal", err)
	}
	return goal(r)
}

// DeleteGoal deletes a goal, or returns sites.ErrGoalNotFound.
func (db *DB) DeleteGoal(ctx context.Context, orgID, siteID uint32, id int64) error {
	oid, sid, err := ids(orgID, siteID)
	if err != nil {
		return sites.ErrGoalNotFound
	}
	n, err := db.q.DeleteGoal(ctx, pgdb.DeleteGoalParams{OrgID: oid, SiteID: sid, ID: id})
	if err != nil {
		return fmt.Errorf("delete goal: %w", err)
	}
	if n == 0 {
		return sites.ErrGoalNotFound
	}
	return nil
}

func ids(orgID, siteID uint32) (int32, int32, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return 0, 0, err
	}
	sid, err := dbID(siteID)
	return oid, sid, err
}

// goalErr maps no rows to ErrGoalNotFound, a unique violation to ErrGoalExists and a check violation
// (a constraint the application validates first) to ErrInvalidGoal.
func goalErr(op string, err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sites.ErrGoalNotFound
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return sites.ErrGoalExists
	case errors.As(err, &pgErr) && pgErr.Code == "23514":
		return fmt.Errorf("%w: %s", sites.ErrInvalidGoal, pgErr.ConstraintName)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func goals(rows []pgdb.Goal) ([]sites.Goal, error) {
	out := make([]sites.Goal, len(rows))
	for i, r := range rows {
		g, err := goal(r)
		if err != nil {
			return nil, err
		}
		out[i] = g
	}
	return out, nil
}

// goal maps a row; identity columns are always positive, so the conversions are lossless.
func goal(r pgdb.Goal) (sites.Goal, error) {
	g := sites.Goal{
		ID: r.ID, OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Name: r.Name, MatchType: r.MatchType,
		MatchValue: r.MatchValue, Value: r.Value, Archived: r.Archived, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		ValueMode: r.ValueMode,
	}
	if err := json.Unmarshal(r.Conditions, &g.Conditions); err != nil {
		return sites.Goal{}, fmt.Errorf("goal %d conditions: %w", r.ID, err)
	}
	if len(g.Conditions) == 0 {
		g.Conditions = nil
	}
	return g, nil
}

// conditionsJSON encodes validated conditions; none is [] (the column is NOT NULL).
func conditionsJSON(cs []sites.PropCondition) []byte {
	if len(cs) == 0 {
		return []byte("[]")
	}
	b, _ := json.Marshal(cs) // plain strings: cannot fail
	return b
}
