package iam

import (
	"context"
	"errors"

	"github.com/adnek-com/adnek/internal/authz"
)

// IngestGrant is a service token the collector accepts on POST /api/v1/ingest/events: its hash and the sites it may
// write events for.
type IngestGrant struct {
	Hash    string
	ID      int64
	OrgID   uint32
	SiteIDs []uint32
}

// IngestTokens resolves every active service token with ingest:write to the sites of siteIDs (by org) it may write
// events for, with the same rules as a request (scopes, the token's site list, the service account's role and grants;
// user-management §6.2). The collector keeps the result in its registry and recomputes it at every refresh, so a
// revocation or a narrowed account takes effect within the refresh interval. Tokens covering no site are left out.
// A token whose service account or org disappears or expires between the queries is left out too, so one such token
// never fails the whole refresh (nor a collector's start).
func (s *Service) IngestTokens(ctx context.Context, siteIDs map[uint32][]uint32) ([]IngestGrant, error) {
	toks, err := s.store.IngestTokens(ctx)
	if err != nil {
		return nil, err
	}
	type grants struct {
		g    authz.Grants
		pol  map[uint32]authz.OrgPolicy
		gone bool // the account was not found (deleted, disabled or expired since the token query)
	}
	byAccount := map[int64]grants{}
	now := s.now()
	var out []IngestGrant
	for _, t := range toks {
		if t.Kind != TokenKindService || t.UserID != 0 || t.RevokedAt != nil || !t.OwnerActive ||
			(t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)) || len(siteIDs[t.OrgID]) == 0 {
			continue
		}
		p := authz.Principal{
			OrgID: t.OrgID, Kind: authz.KindServiceAccount, ServiceAccountID: t.ServiceAccountID, AuthMethod: "token",
			Cred: authz.Credential{ID: t.ID, Type: authz.CredServiceToken, Scopes: tokenScopes(t), SiteIDs: t.SiteIDs},
		}
		if t.ServiceAccountID == 0 { // not migrated yet (before M2): its future legacy account's role admin, as in VerifyToken
			pol, err := s.store.OrgPolicy(ctx, t.OrgID)
			if errors.Is(err, ErrNotFound) { // the org was deleted since the token query
				continue
			}
			if err != nil {
				return nil, err
			}
			p.Grants = authz.Grants{Orgs: map[uint32]authz.Membership{t.OrgID: {Role: authz.RoleAdmin}}}
			p.Policies = map[uint32]authz.OrgPolicy{t.OrgID: pol}
		} else {
			g, ok := byAccount[t.ServiceAccountID]
			if !ok {
				g.g, g.pol, err = s.store.ServiceAccountGrants(ctx, t.ServiceAccountID)
				if g.gone = errors.Is(err, ErrNotFound); err != nil && !g.gone {
					return nil, err
				}
				byAccount[t.ServiceAccountID] = g
			}
			if g.gone {
				continue
			}
			p.Grants, p.Policies = g.g, g.pol
		}
		var ids []uint32
		for _, id := range siteIDs[t.OrgID] {
			if authz.Decide(p, authz.IngestWrite, authz.Site(t.OrgID, id, false)).Allowed() {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			out = append(out, IngestGrant{Hash: t.Hash, ID: t.ID, OrgID: t.OrgID, SiteIDs: ids})
		}
	}
	return out, nil
}

// TouchTokens records that the collector accepted events with these ingest tokens (last_used_at, at most once a
// minute each).
func (s *Service) TouchTokens(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.store.TouchTokens(ctx, ids)
}

// tokenScopes are the effective scopes of a token: scopes_v2, else the mapped legacy scopes; never nil (a token never
// falls back to plain role permissions, nil = session).
func tokenScopes(t Token) []authz.Permission {
	scopes := t.Scopes
	if scopes == nil {
		scopes = authz.MapLegacyScopes(t.LegacyScopes)
	}
	if scopes == nil {
		scopes = []authz.Permission{}
	}
	return scopes
}
