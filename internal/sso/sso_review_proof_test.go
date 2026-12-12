package sso

import (
	"net/http"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/iam"
)

// SEC-01 regression (review proof): an account pre-created by an attacker with the victim's address (copied-link
// invitation, email never verified, attacker knows the password) must not be linked to the victim's IdP identity on
// the victim's first SSO sign-in. Once the address is verified the same sign-in links.
func TestReviewSSOLinksUnverifiedAccount(t *testing.T) {
	h := newHarness(t)
	h.users.users[42] = iam.User{ID: 42, Email: "ada@corp.example", Status: "active", PasswordHash: "attacker-knows-this", EmailVerifiedAt: nil}
	res := h.login(t, StartPath+"?email=ada@corp.example&return_to=/", nil)
	if sc := cookie(res, sessionCookie); sc != nil {
		s := h.users.sessions[sc.Value]
		t.Fatalf("VULNERABLE: IdP identity linked to the pre-existing UNVERIFIED account %d (attacker-controlled password); role %q",
			s.UserID, h.store.members[42])
	}
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusFound || loc != "/login?sso_error=unverified_account" {
		t.Fatalf("callback = %d %q, want sso_error=unverified_account", res.StatusCode, loc)
	}
	if _, linked := h.store.identities["sub-1"]; linked {
		t.Fatal("identity linked although the sign-in was refused")
	}

	now := time.Now()
	u := h.users.users[42]
	u.EmailVerifiedAt = &now
	h.users.users[42] = u
	res = h.login(t, StartPath+"?email=ada@corp.example&return_to=/", nil)
	sc := cookie(res, sessionCookie)
	if sc == nil || h.users.sessions[sc.Value].UserID != 42 {
		t.Fatalf("verified account not linked: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// SEC-09 regression: a step-up counts only with the IdP's proof of a fresh sign-in (auth_time within 10 minutes); a
// plain sign-in without auth_time gets a session that is too old for step-up.
func TestSSOStepUpNeedsFreshAuthTime(t *testing.T) {
	h := newHarness(t)
	h.idp.claims = map[string]any{"auth_time": nil}
	res := h.login(t, StartPath+"?email=ada@corp.example", nil)
	sc := cookie(res, sessionCookie)
	if sc == nil {
		t.Fatalf("login without auth_time = %q, want a session", res.Header.Get("Location"))
	}
	if s := h.users.sessions[sc.Value]; time.Since(s.AuthTime) <= 10*time.Minute {
		t.Errorf("session auth_time %v: a sign-in without auth_time must not count as a fresh step-up", s.AuthTime)
	}
	for name, at := range map[string]any{"missing": nil, "old": time.Now().Add(-time.Hour).Unix()} {
		h.idp.claims = map[string]any{"auth_time": at}
		res2 := h.get(StartPath+"?reauth=1&return_to=/x", sc)
		q := h.idp.authorize(t, res2.Header.Get("Location"))
		res3 := h.get(CallbackPath+"?"+q.Encode(), cookie(res2, stateCookie), sc)
		if loc := res3.Header.Get("Location"); loc != "/login?sso_error=stale" || cookie(res3, sessionCookie) != nil {
			t.Errorf("%s auth_time step-up = %q, want sso_error=stale and no session", name, loc)
		}
	}
	h.idp.claims = nil
	res2 := h.get(StartPath+"?reauth=1&return_to=/x", sc)
	q := h.idp.authorize(t, res2.Header.Get("Location"))
	if res3 := h.get(CallbackPath+"?"+q.Encode(), cookie(res2, stateCookie), sc); res3.Header.Get("Location") != "/x" {
		t.Errorf("fresh step-up = %q", res3.Header.Get("Location"))
	}
}
