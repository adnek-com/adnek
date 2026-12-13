package iam

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

// ingestStore serves the calls of IngestTokens; any other Store method panics (nil embedded interface).
type ingestStore struct {
	Store
	toks   []Token
	grants map[int64]authz.Grants
	calls  map[int64]int
}

func (s *ingestStore) IngestTokens(context.Context) ([]Token, error) { return s.toks, nil }

func (s *ingestStore) ServiceAccountGrants(_ context.Context, id int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	s.calls[id]++
	if id == 13 {
		return authz.Grants{}, nil, errors.New("connection reset")
	}
	g, ok := s.grants[id]
	if !ok { // deleted, disabled or expired since the token query
		return authz.Grants{}, nil, ErrNotFound
	}
	return g, map[uint32]authz.OrgPolicy{}, nil
}

func (s *ingestStore) OrgPolicy(_ context.Context, orgID uint32) (authz.OrgPolicy, error) {
	if orgID == 3 { // deleted since the token query
		return authz.OrgPolicy{}, ErrNotFound
	}
	return authz.OrgPolicy{}, nil
}

func TestIngestTokens(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	admin := authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}}
	viewer := authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}
	ingest := []authz.Permission{authz.IngestWrite}
	st := &ingestStore{calls: map[int64]int{}, grants: map[int64]authz.Grants{10: admin, 11: viewer}, toks: []Token{
		{ID: 1, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 10, Hash: "all", Scopes: ingest, OwnerActive: true},
		{ID: 2, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 10, Hash: "one", Scopes: ingest, SiteIDs: []uint32{3}, OwnerActive: true},
		{ID: 3, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 10, Hash: "stats", Scopes: []authz.Permission{authz.StatsRead}, OwnerActive: true},
		{ID: 4, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 11, Hash: "viewer", Scopes: ingest, OwnerActive: true},
		{ID: 5, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 10, Hash: "expired", Scopes: ingest, OwnerActive: true, ExpiresAt: &past},
		{ID: 6, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 10, Hash: "disabled", Scopes: ingest},
		{ID: 7, OrgID: 1, Kind: TokenKindService, Hash: "legacy", LegacyScopes: []string{"ingest"}, OwnerActive: true},
		{ID: 8, OrgID: 2, Kind: TokenKindService, ServiceAccountID: 10, Hash: "other org", Scopes: ingest, OwnerActive: true},
		{ID: 9, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 12, Hash: "account gone", Scopes: ingest, OwnerActive: true},
		{ID: 10, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 12, Hash: "account gone 2", Scopes: ingest, OwnerActive: true},
		{ID: 11, OrgID: 3, Kind: TokenKindService, Hash: "org gone", LegacyScopes: []string{"ingest"}, OwnerActive: true},
	}}
	s, err := New(st, Config{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.IngestTokens(context.Background(), map[uint32][]uint32{1: {3, 4}, 2: {9}, 3: {7}})
	if err != nil {
		t.Fatal(err)
	}
	byHash := map[string][]uint32{}
	for _, g := range got {
		byHash[g.Hash] = g.SiteIDs
	}
	want := map[string][]uint32{"all": {3, 4}, "one": {3}, "legacy": {3, 4}}
	if len(byHash) != len(want) {
		t.Errorf("got %v, want %v", byHash, want)
	}
	for h, ids := range want {
		if !slices.Equal(byHash[h], ids) {
			t.Errorf("%s: %v, want %v", h, byHash[h], ids)
		}
	}
	if st.calls[10] != 1 || st.calls[12] != 1 {
		t.Errorf("grants of one account loaded %v times", st.calls)
	}
	// Any other error fails the refresh, which keeps the last good credentials.
	st.toks = append(st.toks, Token{ID: 12, OrgID: 1, Kind: TokenKindService, ServiceAccountID: 13, Hash: "db error", Scopes: ingest, OwnerActive: true})
	if _, err := s.IngestTokens(context.Background(), map[uint32][]uint32{1: {3}}); err == nil {
		t.Error("a store error was swallowed")
	}
}

func TestPublishableKeyFormat(t *testing.T) {
	k := NewToken(PrefixPublishable)
	if p, ok := ParseToken(k); !ok || p != PrefixPublishable || len(k) != 54 {
		t.Fatalf("%q: %q %v", k, p, ok)
	}
	last := "x"
	if k[53] == 'x' {
		last = "y"
	}
	if _, ok := ParseToken(k[:53] + last); ok {
		t.Error("bad checksum accepted")
	}
}
