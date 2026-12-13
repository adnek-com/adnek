package postgres

import (
	"context"
	"fmt"
	"math"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ErrorGroupStates returns the stored triage states of a site's exception groups (groups without a row are open).
func (db *DB) ErrorGroupStates(ctx context.Context, orgID, siteID uint32) ([]sites.ErrorGroupState, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	sid, err := dbID(siteID)
	if err != nil {
		return nil, err
	}
	rows, err := db.q.ListErrorGroupStates(ctx, pgdb.ListErrorGroupStatesParams{OrgID: oid, SiteID: sid})
	if err != nil {
		return nil, fmt.Errorf("list error group states: %w", err)
	}
	out := make([]sites.ErrorGroupState, len(rows))
	for i, r := range rows {
		out[i] = errorGroupState(r)
	}
	return out, nil
}

// SetErrorGroupState validates s and stores it as the state of its group (insert or replace); errors wrap
// sites.ErrInvalidErrorGroupState. The caller checks that the site belongs to the org.
func (db *DB) SetErrorGroupState(ctx context.Context, s sites.ErrorGroupState) (sites.ErrorGroupState, error) {
	if err := s.Validate(); err != nil {
		return sites.ErrorGroupState{}, err
	}
	oid, err := dbID(s.OrgID)
	if err != nil {
		return sites.ErrorGroupState{}, err
	}
	sid, err := dbID(s.SiteID)
	if err != nil {
		return sites.ErrorGroupState{}, err
	}
	r, err := db.q.UpsertErrorGroupState(ctx, pgdb.UpsertErrorGroupStateParams{OrgID: oid, SiteID: sid, Fingerprint: s.Fingerprint,
		State: s.State, ResolvedInRelease: s.ResolvedInRelease, IgnoredUntil: s.IgnoredUntil, IgnoreCount: int32(s.IgnoreCount),
		IgnoreBase: int64(min(s.IgnoreBase, math.MaxInt64)), Note: s.Note, UpdatedBy: nullID(s.UpdatedBy)})
	if err != nil {
		return sites.ErrorGroupState{}, fmt.Errorf("set error group state: %w", err)
	}
	return errorGroupState(r), nil
}

func errorGroupState(r pgdb.ErrorGroup) sites.ErrorGroupState {
	return sites.ErrorGroupState{OrgID: uint32(r.OrgID), SiteID: uint32(r.SiteID), Fingerprint: r.Fingerprint, State: r.State,
		ResolvedInRelease: r.ResolvedInRelease, IgnoredUntil: r.IgnoredUntil, IgnoreCount: int(r.IgnoreCount),
		IgnoreBase: uint64(max(r.IgnoreBase, 0)), Note: r.Note, UpdatedBy: r.UpdatedBy.Int64, UpdatedAt: r.UpdatedAt}
}
