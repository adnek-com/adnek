//go:build integration

package postgres

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/oauth"
)

// TestOAuthStore checks the transactional guarantees the authorization server relies on: a code and a refresh
// token are redeemed at most once under concurrency, grants die with the membership, the CIMD cache never
// overwrites a registered client, and cleanup removes expired rows.
func TestOAuthStore(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateUser(ctx, iam.User{Email: "ana@example.com", Status: "active", Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AddMembership(ctx, org.ID, u.ID, authz.Membership{Role: authz.RoleAnalyst}, 0); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.CreateOAuthClient(ctx, oauth.Client{ID: "dcr_1", Registration: oauth.RegDCR, Name: "CLI",
		RedirectURIs: []string{"http://127.0.0.1/cb"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveCIMDClient(ctx, oauth.Client{ID: "dcr_1", Name: "Hijack", RedirectURIs: []string{"https://evil.example/cb"}}); err != nil {
		t.Fatal(err)
	}
	if c, err := db.OAuthClient(ctx, "dcr_1"); err != nil || c.Name != "CLI" || c.Registration != oauth.RegDCR || c.AuthMethod != "none" {
		t.Errorf("dcr client after CIMD upsert = %+v, %v", c, err)
	}
	exp := now.Add(time.Hour)
	cimd := oauth.Client{ID: "https://app.example/client.json", Name: "App", LogoURI: "https://app.example/l.png",
		RedirectURIs: []string{"https://app.example/cb"}, Metadata: []byte(`{"client_name":"App"}`), MetadataExpiresAt: &exp}
	for range 2 { // insert, then refresh the cache
		if err := db.SaveCIMDClient(ctx, cimd); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := db.OAuthClient(ctx, cimd.ID); err != nil || c.Registration != oauth.RegCIMD || c.LogoURI != cimd.LogoURI ||
		c.MetadataExpiresAt == nil || !slices.Equal(c.RedirectURIs, cimd.RedirectURIs) {
		t.Errorf("cimd client = %+v, %v", c, err)
	}
	if _, err := db.OAuthClient(ctx, "nope"); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("unknown client: %v", err)
	}

	code := oauth.Code{Hash: []byte("code-1"), ClientID: "dcr_1", UserID: u.ID, OrgID: org.ID, RedirectURI: "http://127.0.0.1/cb",
		CodeChallenge: "c", Resource: "https://a.example/mcp", Scopes: []authz.Permission{authz.StatsRead}, SiteIDs: []uint32{},
		RefreshDays: 30, ExpiresAt: now.Add(time.Minute), AALFromIdP: true}
	if err := db.CreateOAuthCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if c, err := db.OAuthCode(ctx, code.Hash); err != nil || c.SiteIDs == nil || len(c.SiteIDs) != 0 || c.UsedAt != nil || c.GrantID != 0 ||
		!c.AALFromIdP { // IAM-5: the consent session's IdP MFA reaches the grant
		t.Errorf("code = %+v, %v (empty site list must stay distinct from nil)", c, err)
	}
	grant := oauth.Grant{OrgID: org.ID, UserID: u.ID, ClientID: "dcr_1", Resource: code.Resource, Scopes: code.Scopes,
		RefreshDays: 30, ExpiresAt: now.Add(oauth.MaxGrantAge)}
	tok := func(name, kind string) oauth.Token {
		return oauth.Token{Hash: []byte(name), Kind: kind, ExpiresAt: now.Add(time.Hour)}
	}

	// Concurrent redemptions: exactly one wins.
	var wg sync.WaitGroup
	errs := make([]error, 5)
	grants := make([]oauth.Grant, 5)
	for i := range errs {
		wg.Go(func() {
			n := string(rune('a' + i))
			grants[i], errs[i] = db.RedeemOAuthCode(ctx, code.Hash, grant, tok("at-"+n, oauth.KindAccess), tok("rt-"+n, oauth.KindRefresh))
		})
	}
	wg.Wait()
	var won oauth.Grant
	wins := 0
	for i, err := range errs {
		switch {
		case err == nil:
			wins++
			won = grants[i]
		case !errors.Is(err, oauth.ErrUsed):
			t.Errorf("redeem: %v", err)
		}
	}
	if wins != 1 || won.ID == 0 {
		t.Fatalf("wins = %d", wins)
	}
	if c, _ := db.OAuthCode(ctx, code.Hash); c.UsedAt == nil || c.GrantID != won.ID {
		t.Errorf("code after redemption = %+v", c)
	}
	var rt []byte
	for _, n := range "abcde" {
		if _, g, err := db.OAuthToken(ctx, []byte("rt-"+string(n))); err == nil {
			rt = []byte("rt-" + string(n))
			if g.ID != won.ID || g.SiteIDs != nil || g.RefreshDays != 30 || !slices.Equal(g.Scopes, grant.Scopes) {
				t.Errorf("grant = %+v", g)
			}
		}
	}
	if rt == nil {
		t.Fatal("winner's refresh token not stored")
	}

	// Concurrent rotations of one refresh token: exactly one wins.
	for i := range errs {
		wg.Go(func() {
			n := string(rune('a' + i))
			errs[i] = db.RotateOAuthRefresh(ctx, rt, oauth.Token{Hash: []byte("at2-" + n), GrantID: won.ID, Kind: oauth.KindAccess, ExpiresAt: now.Add(time.Hour)},
				oauth.Token{Hash: []byte("rt2-" + n), GrantID: won.ID, Kind: oauth.KindRefresh, ExpiresAt: now.Add(time.Hour)})
		})
	}
	wg.Wait()
	wins = 0
	for _, err := range errs {
		if err == nil {
			wins++
		} else if !errors.Is(err, oauth.ErrUsed) {
			t.Errorf("rotate: %v", err)
		}
	}
	if wins != 1 {
		t.Errorf("rotation wins = %d", wins)
	}
	if t0, _, err := db.OAuthToken(ctx, rt); err != nil || t0.UsedAt == nil {
		t.Errorf("rotated token = %+v, %v", t0, err)
	}

	if err := db.RevokeOAuthGrant(ctx, won.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeOAuthGrant(ctx, won.ID); err != nil {
		t.Errorf("second revoke: %v", err)
	}
	if _, g, _ := db.OAuthToken(ctx, rt); g.RevokedAt == nil {
		t.Error("grant not revoked")
	}
	if orgs, err := db.OAuthOrgs(ctx, []uint32{org.ID, 999}); err != nil || len(orgs) != 1 || orgs[0].Name != "Acme" || orgs[0].ClientAllowlist {
		t.Errorf("orgs = %+v, %v", orgs, err)
	}

	// Removing the member deletes the grant with its tokens (§2.2).
	code2 := code
	code2.Hash = []byte("code-2")
	if err := db.CreateOAuthCode(ctx, code2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RedeemOAuthCode(ctx, code2.Hash, grant, tok("at-x", oauth.KindAccess), tok("rt-x", oauth.KindRefresh)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM memberships WHERE org_id = $1 AND user_id = $2`, org.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.OAuthToken(ctx, []byte("at-x")); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("token after member removal: %v", err)
	}
	code3 := code
	code3.Hash = []byte("code-3")
	if err := db.CreateOAuthCode(ctx, code3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RedeemOAuthCode(ctx, code3.Hash, grant, tok("at-y", oauth.KindAccess), tok("rt-y", oauth.KindRefresh)); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("redeem without membership: %v", err)
	}

	// Cleanup: expired codes and tokens, and the unused DCR client (its grants are gone).
	if err := db.DeleteExpiredOAuth(ctx, now.Add(2*time.Hour), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.OAuthCode(ctx, code3.Hash); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("expired code kept: %v", err)
	}
	if _, err := db.OAuthClient(ctx, "dcr_1"); !errors.Is(err, iam.ErrNotFound) {
		t.Errorf("unused DCR client kept: %v", err)
	}
	if _, err := db.OAuthClient(ctx, cimd.ID); err != nil {
		t.Errorf("CIMD client deleted: %v", err)
	}
}
