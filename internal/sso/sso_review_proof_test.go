package sso

import (
	"net/http"
	"net/url"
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

// A known IdP link signs in only while the account's email domain is verified by the org: links survive IdP changes
// and domain removal, and must not keep reaching an account the org no longer vouches for.
func TestSSOKnownLinkNeedsVerifiedDomain(t *testing.T) {
	h := newHarness(t)
	sc := cookie(h.login(t, StartPath+"?email=ada@corp.example", nil), sessionCookie)
	if sc == nil || h.store.identities["sub-1"] == 0 {
		t.Fatal("first sign-in did not link")
	}
	// corp.example is removed; the IdP (perhaps a new one) still asserts sub-1, now with an address at another
	// verified domain of the org.
	now := time.Now()
	h.store.domains["other.example"] = &Domain{Domain: "other.example", VerifiedAt: &now}
	if err := h.svc.DeleteDomain(t.Context(), 1, "corp.example"); err != nil {
		t.Fatal(err)
	}
	h.idp.claims = map[string]any{"email": "ada@other.example"}
	res := h.login(t, StartPath+"?email=ada@other.example", nil)
	if loc := res.Header.Get("Location"); loc != "/login?sso_error=domain" || cookie(res, sessionCookie) != nil {
		t.Fatalf("known link after domain removal = %q, want sso_error=domain and no session", loc)
	}
	// Verified again, the link works.
	h.store.domains["corp.example"] = &Domain{Domain: "corp.example", VerifiedAt: &now}
	if res := h.login(t, StartPath+"?email=ada@other.example", nil); cookie(res, sessionCookie) == nil {
		t.Fatalf("known link with a verified domain = %q", res.Header.Get("Location"))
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

// IAM-3: an existing account with its own second factor, or with memberships in other orgs, is not linked by email
// on an SSO sign-in (the org's IdP would get past the user's MFA and into the other orgs); signed in as the account,
// the user links it.
func TestSSOEmailLinkNeedsTheAccount(t *testing.T) {
	now := time.Now()
	for name, u := range map[string]iam.User{
		"own second factor": {ID: 42, Email: "ada@corp.example", Status: "active", EmailVerifiedAt: &now, TOTPSecretEnc: []byte{1}},
		"other org":         {ID: 42, Email: "ada@corp.example", Status: "active", EmailVerifiedAt: &now},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.users.users[42] = u
			h.store.elsewhere = map[int64]uint32{}
			if !u.HasSecondFactor() {
				h.store.elsewhere[42] = 7
			}
			res := h.login(t, StartPath+"?email=ada@corp.example&return_to=/", nil)
			if loc := res.Header.Get("Location"); cookie(res, sessionCookie) != nil || loc != "/login?sso_error=link_required" {
				t.Fatalf("callback = %d %q, want sso_error=link_required and no session", res.StatusCode, loc)
			}
			if _, linked := h.store.identities["sub-1"]; linked {
				t.Fatal("identity linked although the sign-in was refused")
			}
			// Signed in as the account, the same sign-in links it.
			h.users.sessions["own"] = iam.Session{ID: 99, UserID: 42}
			own := &http.Cookie{Name: sessionCookie, Value: "own"}
			res = h.get(StartPath+"?email=ada@corp.example&return_to=/", own)
			q := h.idp.authorize(t, res.Header.Get("Location"))
			res = h.get(CallbackPath+"?"+q.Encode(), cookie(res, stateCookie), own)
			if sc := cookie(res, sessionCookie); sc == nil || h.users.sessions[sc.Value].UserID != 42 {
				t.Fatalf("signed-in link refused: %d %q", res.StatusCode, res.Header.Get("Location"))
			}
		})
	}
}

// IAM-3 over SAML: the ACS is a cross-site POST that carries no SameSite=Lax session cookie, so the signed-in user
// comes from the sealed state of the start request.
func TestSAMLEmailLinkNeedsTheAccount(t *testing.T) {
	h, f := newSAMLHarness(t, nil)
	now := time.Now()
	h.users.users[42] = iam.User{ID: 42, Email: "ada@corp.example", Status: "active", EmailVerifiedAt: &now, TOTPSecretEnc: []byte{1}}
	if loc := h.samlLogin(t, f, respOpts{}).Header.Get("Location"); loc != "/login?sso_error=link_required" {
		t.Fatalf("acs → %q, want sso_error=link_required", loc)
	}
	h.users.sessions["own"] = iam.Session{ID: 99, UserID: 42}
	req, q, st := h.samlStart(t, StartPath+"?email=ada@corp.example&return_to=/", &http.Cookie{Name: sessionCookie, Value: "own"})
	res := h.acs(url.Values{"SAMLResponse": {b64(f.response(t, h.svc, req.ID, respOpts{}))}, "RelayState": {q.Get("RelayState")}}, st)
	if sc := cookie(res, sessionCookie); sc == nil || h.users.sessions[sc.Value].UserID != 42 {
		t.Fatalf("signed-in SAML link refused: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// NEW-1: an instance administrator is never linked by email alone (the org's IdP would get an instance-admin session).
func TestSSOEmailLinkRefusesInstanceAdmin(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	h.users.users[42] = iam.User{ID: 42, Email: "ada@corp.example", Status: "active", EmailVerifiedAt: &now, IsInstanceAdmin: true}
	res := h.login(t, StartPath+"?email=ada@corp.example&return_to=/", nil)
	if loc := res.Header.Get("Location"); cookie(res, sessionCookie) != nil || loc != "/login?sso_error=link_required" {
		t.Fatalf("callback = %d %q, want sso_error=link_required", res.StatusCode, loc)
	}
}
