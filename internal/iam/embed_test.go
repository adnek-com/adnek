package iam

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

func validProfile() EmbedProfile {
	return EmbedProfile{ID: 7, OrgID: 1, Name: "Customers", SiteIDs: []uint32{2, 1, 2}, FilterDimension: "props.srv_customer_id", Enabled: true}
}

// TestEmbedProfileRules: only trusted dimensions, never the visitor or error_text class, EmbedOK tools only, lifetime
// at most 60 minutes; defaults filled in.
func TestEmbedProfileRules(t *testing.T) {
	p := validProfile()
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.SiteIDs, []uint32{1, 2}) || !slices.Equal(p.Tools, []string{"get_anomalies", "get_timeseries", "query", "render_chart"}) ||
		!slices.Equal(p.Classes, []string{"aggregate"}) || p.TTLMinutes != 15 || p.QuotaPerMin != 20 {
		t.Errorf("defaults: %+v", p)
	}
	for name, change := range map[string]func(*EmbedProfile){
		"browser property":       func(p *EmbedProfile) { p.FilterDimension = "props.customer_id" },
		"visit browser property": func(p *EmbedProfile) { p.FilterDimension = "visit_props.customer_id" },
		"user id":                func(p *EmbedProfile) { p.FilterDimension = "user_id" },
		"country":                func(p *EmbedProfile) { p.FilterDimension = "country" },
		"srv prefix only":        func(p *EmbedProfile) { p.FilterDimension = "props.srv_" },
		"quote in key":           func(p *EmbedProfile) { p.FilterDimension = "props.srv_a'b" },
		"visitor class":          func(p *EmbedProfile) { p.Classes = []string{"aggregate", "visitor"} },
		"error_text class":       func(p *EmbedProfile) { p.Classes = []string{"error_text"} },
		"non-embed tool":         func(p *EmbedProfile) { p.Tools = []string{"query", "list_visits"} },
		"lifetime over 60":       func(p *EmbedProfile) { p.TTLMinutes = 61 },
		"negative quota":         func(p *EmbedProfile) { p.QuotaPerMin = -1 },
		"quota over 600":         func(p *EmbedProfile) { p.QuotaPerMin = 601 },
		"no site":                func(p *EmbedProfile) { p.SiteIDs = nil },
		"empty name":             func(p *EmbedProfile) { p.Name = "  " },
	} {
		p := validProfile()
		change(&p)
		if err := p.Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want invalid", name, err)
		}
	}
	p = validProfile()
	p.FilterDimension, p.Classes = "visit_props.srv_tenant.id", []string{"commerce"}
	if err := p.Validate(); err != nil || !slices.Equal(p.Classes, []string{"aggregate", "commerce"}) {
		t.Errorf("visit-level trusted dimension with commerce: %v %v", err, p.Classes)
	}
}

// TestEmbedTokenFormat: the token carries only the profile's settings plus the subject, is signed, expires and is for
// /mcp/embed only; subjects are checked.
func TestEmbedTokenFormat(t *testing.T) {
	key, now := []byte("k"), time.Now()
	p := validProfile()
	_ = p.Validate()
	tok, c, err := MintEmbed(key, p, 10, "c-42", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok, PrefixEmbed) || c.Org != 1 || c.Profile != 7 || c.Dim != p.FilterDimension || c.Sub != "c-42" || c.Act != 10 ||
		!slices.Equal(c.Sites, p.SiteIDs) || c.Exp != now.Add(15*time.Minute).Unix() {
		t.Errorf("token %s claims %+v", tok, c)
	}
	if got, err := ParseEmbed(key, tok, now.Add(14*time.Minute)); err != nil || got.Sub != "c-42" {
		t.Errorf("parse: %+v %v", got, err)
	}
	for name, at := range map[string]time.Time{"expired": now.Add(15 * time.Minute), "issued in the future": now.Add(-2 * time.Minute)} {
		if _, err := ParseEmbed(key, tok, at); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ParseEmbed([]byte("other"), tok, now); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("other key: %v", err)
	}
	if _, err := ParseEmbed(nil, tok, now); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("no key: %v", err)
	}
	for _, s := range []string{"", "a b", "a/b", "ä", strings.Repeat("x", 129), "x\n"} {
		if _, _, err := MintEmbed(key, p, 10, s, now); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("subject %q: %v", s, err)
		}
	}
	if _, _, err := MintEmbed(nil, p, 10, "c-42", now); !errors.Is(err, ErrDisabled) {
		t.Errorf("no key: %v", err)
	}
}

type profileMap map[int64]EmbedProfile

func (m profileMap) EmbedProfile(_ context.Context, org uint32, id int64) (EmbedProfile, error) {
	p, ok := m[id]
	if !ok || p.OrgID != org {
		return p, ErrNotFound
	}
	return p, nil
}

type minterFunc func(org uint32, id int64) (authz.Principal, error)

func (f minterFunc) TokenPrincipal(_ context.Context, org uint32, id int64) (authz.Principal, error) {
	return f(org, id)
}

// TestEmbedVerify: the principal is the minter's role with the embed credential, narrowed to the profile as it is
// now; a disabled profile, a revoked minter, a minter without embed:mint, a personal or agent token are refused.
func TestEmbedVerify(t *testing.T) {
	key, now := []byte("k"), time.Now()
	p := validProfile()
	p.Classes = []string{"commerce"}
	_ = p.Validate()
	profiles := profileMap{7: p}
	minter := authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 3, OrgID: 1,
		Cred:     authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: []authz.Permission{authz.EmbedMint}},
		Grants:   authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true}}}
	cur := minter
	var revoked bool
	e := &EmbedAuth{Key: key, Profiles: profiles, Tokens: minterFunc(func(org uint32, id int64) (authz.Principal, error) {
		if revoked || org != 1 || id != 10 {
			return authz.Principal{}, ErrUnauthenticated
		}
		return cur, nil
	}), Now: func() time.Time { return now }}
	tok, _, _ := MintEmbed(key, p, 10, "c-42", now)
	s, err := e.Verify(t.Context(), tok)
	if err != nil {
		t.Fatal(err)
	}
	pr := s.Principal
	if pr.Via != authz.ViaMCP || pr.Cred.Type != authz.CredEmbed || pr.Cred.ID != 10 || !slices.Equal(pr.Cred.Scopes, []authz.Permission{authz.StatsRead}) ||
		!slices.Equal(pr.Cred.SiteIDs, []uint32{1, 2}) || *pr.Cred.Restrictions.RowFilter != (authz.RowFilter{Dimension: "props.srv_customer_id", Value: "c-42"}) ||
		!slices.Equal(pr.Cred.Restrictions.DenyClasses, []string{"error_text", "visitor"}) || s.Quota != 20 {
		t.Errorf("session %+v", s)
	}
	// The profile narrows tokens minted before a change: commerce off, one tool and one site fewer.
	p2 := p
	p2.Classes, p2.Tools, p2.SiteIDs = []string{"aggregate"}, []string{"query"}, []uint32{2}
	profiles[7] = p2
	if s, err = e.Verify(t.Context(), tok); err != nil || !slices.Contains(s.Principal.Cred.Restrictions.DenyClasses, "commerce") ||
		!slices.Equal(s.Claims.Tools, []string{"query"}) || !slices.Equal(s.Principal.Cred.SiteIDs, []uint32{2}) {
		t.Errorf("narrowed: %+v %v", s, err)
	}
	profiles[7] = p
	for name, f := range map[string]func(){
		"disabled profile": func() { q := p; q.Enabled = false; profiles[7] = q },
		"deleted profile":  func() { delete(profiles, 7) },
		"other dimension":  func() { q := p; q.FilterDimension = "props.srv_other"; profiles[7] = q },
		"revoked minter":   func() { revoked = true },
		"minter lost scope": func() {
			cur.Cred.Scopes = []authz.Permission{authz.StatsRead}
		},
		"minter is a personal token": func() { cur.Kind, cur.Cred.Type = authz.KindUser, authz.CredPersonalToken },
		"minter is an agent":         func() { cur.AgentAccount = &authz.AgentAccount{} },
		"minter is a viewer": func() {
			cur.Grants = authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}
		},
	} {
		f()
		if _, err := e.Verify(t.Context(), tok); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: %v, want unauthenticated", name, err)
		}
		profiles[7], revoked, cur = p, false, minter
	}

	// Key rotation: after ADNEK_SECRET_KEY changes, tokens of the previous key verify only if they were issued before the
	// rotation (PreviousIssuedBefore: when the current key was first seen), so a restart never reopens the window.
	rotated := &EmbedAuth{Profiles: e.Profiles, Tokens: e.Tokens, Now: e.Now}
	rotated.Key, rotated.PreviousKey, rotated.PreviousIssuedBefore = []byte("new"), key, now.Add(time.Second)
	if _, err := rotated.Verify(t.Context(), tok); err != nil {
		t.Errorf("previous key, issued before the rotation: %v", err)
	}
	newTok, _, _ := MintEmbed([]byte("new"), p, 10, "c-42", now)
	if _, err := rotated.Verify(t.Context(), newTok); err != nil {
		t.Errorf("new key: %v", err)
	}
	rotated.PreviousIssuedBefore = time.Unix(now.Unix(), 0) // iat has whole seconds
	if _, err := rotated.Verify(t.Context(), tok); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("previous key, issued at or after the rotation: %v", err)
	}
	if _, err := e.Verify(t.Context(), newTok); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("new key on a replica without it: %v", err)
	}
}

// TestEmbedLifetimeBound: a token that claims to live longer than EmbedMaxTTL is refused, whatever key signed it, so a
// previous key bounds every token it signed before a rotation to an hour after it.
func TestEmbedLifetimeBound(t *testing.T) {
	key, now := []byte("k"), time.Now()
	p := validProfile()
	_ = p.Validate()
	p.TTLMinutes = EmbedMaxTTL
	if tok, _, _ := MintEmbed(key, p, 10, "c-42", now); !parses(key, tok, now) {
		t.Error("a token of the longest lifetime is refused")
	}
	p.TTLMinutes = EmbedMaxTTL + 1 // a profile cannot have it (Validate): an old key's forged or buggy token
	if tok, _, _ := MintEmbed(key, p, 10, "c-42", now); parses(key, tok, now) {
		t.Error("a token living longer than EmbedMaxTTL verifies")
	}
}

func parses(key []byte, tok string, now time.Time) bool {
	_, err := ParseEmbed(key, tok, now)
	return err == nil
}

// TestEmbedVerifyNarrowing: the minting token's own MCP restrictions (data classes, longest period, toolsets) narrow
// its embed tokens; sites in the trash drop out of a token, and a token left without a site is refused with a reason.
// A use is recorded at most once a minute per profile.
func TestEmbedVerifyNarrowing(t *testing.T) {
	key, now := []byte("k"), time.Now()
	p := validProfile()
	p.Classes = []string{"commerce"}
	_ = p.Validate()
	profiles := profileMap{7: p}
	minter := authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 3, OrgID: 1,
		Cred: authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: []authz.Permission{authz.EmbedMint},
			Restrictions: authz.Restrictions{DenyClasses: []string{"commerce"}, MaxRangeDays: 30, Toolsets: []string{"reporting"},
				Limits: authz.Limits{ReadBytesPerDay: 1 << 30, PerMin: 3}}},
		Grants:   authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin}}},
		Policies: map[uint32]authz.OrgPolicy{1: {MCPEnabled: true}}}
	var used []int64
	e := &EmbedAuth{Key: key, Profiles: profiles, Now: func() time.Time { return now },
		Tokens: minterFunc(func(uint32, int64) (authz.Principal, error) { return minter, nil }),
		Used:   func(_ context.Context, _ uint32, id int64) error { used = append(used, id); return nil }}
	tok, _, _ := MintEmbed(key, p, 10, "c-42", now)
	s, err := e.Verify(t.Context(), tok)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Principal.Cred.Restrictions
	if !slices.Contains(r.DenyClasses, "commerce") || r.MaxRangeDays != 30 || !slices.Equal(r.Toolsets, []string{"reporting"}) ||
		r.Limits != (authz.Limits{ReadBytesPerDay: 1 << 30}) { // the read budget (shared under the minter), not its call limits
		t.Errorf("restrictions %+v, want the minter's on top of the profile's", r)
	}
	if _, err := e.Verify(t.Context(), tok); err != nil || !slices.Equal(used, []int64{7}) {
		t.Errorf("uses recorded %v (%v), want one per minute", used, err)
	}
	now = now.Add(time.Minute)
	if _, err := e.Verify(t.Context(), tok); err != nil || !slices.Equal(used, []int64{7, 7}) {
		t.Errorf("uses recorded %v (%v), want a second one a minute later", used, err)
	}

	q := p
	q.Trashed = []uint32{1}
	profiles[7] = q
	if s, err := e.Verify(t.Context(), tok); err != nil || !slices.Equal(s.Principal.Cred.SiteIDs, []uint32{2}) {
		t.Errorf("one site in the trash: %v %v, want the other", s.Principal.Cred.SiteIDs, err)
	}
	q.Trashed = []uint32{1, 2}
	profiles[7] = q
	if _, err := e.Verify(t.Context(), tok); !errors.Is(err, ErrEmbedNoSites) || !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("every site in the trash: %v", err)
	}
}
