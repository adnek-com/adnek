package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// NavGroups returns the stored open state of the user's report navigation groups (migration 00029); empty when the
// user never changed one.
func (db *DB) NavGroups(ctx context.Context, userID int64) (map[string]bool, error) {
	var raw []byte
	err := db.Pool.QueryRow(ctx, `SELECT nav_groups FROM user_preferences WHERE user_id = $1`, userID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("nav groups: %w", err)
	}
	out := map[string]bool{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("nav groups: %w", err)
	}
	return out, nil
}

// SetNavGroups merges groups into the user's stored navigation state (one jsonb concatenation, so two tabs saving
// different groups do not overwrite each other).
func (db *DB) SetNavGroups(ctx context.Context, userID int64, groups map[string]bool) error {
	raw, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	_, err = db.Pool.Exec(ctx, `INSERT INTO user_preferences (user_id, nav_groups) VALUES ($1, $2::jsonb)
ON CONFLICT (user_id) DO UPDATE SET nav_groups = user_preferences.nav_groups || excluded.nav_groups, updated_at = now()`, userID, raw)
	if err != nil {
		return fmt.Errorf("set nav groups: %w", err)
	}
	return nil
}
