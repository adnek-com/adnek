package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/storage/postgres/pgdb"
)

// ChannelRules returns an org's custom channel rules in order (none if it never saved any).
func (db *DB) ChannelRules(ctx context.Context, orgID uint32) ([]sites.ChannelRule, error) {
	oid, err := dbID(orgID)
	if err != nil {
		return nil, err
	}
	raw, err := db.q.GetChannelRules(ctx, oid)
	if errors.Is(err, pgx.ErrNoRows) {
		return []sites.ChannelRule{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get channel rules: %w", err)
	}
	rules := []sites.ChannelRule{}
	if err := json.Unmarshal(raw, &rules); err != nil {
		return nil, fmt.Errorf("decode channel rules: %w", err)
	}
	return rules, nil
}

// SetChannelRules validates rules and replaces the org's list (errors wrap sites.ErrInvalidChannelRules).
func (db *DB) SetChannelRules(ctx context.Context, orgID uint32, rules []sites.ChannelRule) error {
	if rules == nil {
		rules = []sites.ChannelRule{}
	}
	if err := sites.ValidateChannelRules(rules); err != nil {
		return err
	}
	oid, err := dbID(orgID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return fmt.Errorf("encode channel rules: %w", err)
	}
	if err := db.q.SetChannelRules(ctx, pgdb.SetChannelRulesParams{OrgID: oid, Rules: raw}); err != nil {
		return fmt.Errorf("set channel rules: %w", err)
	}
	return nil
}
