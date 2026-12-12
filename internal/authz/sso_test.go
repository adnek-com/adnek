package authz

import (
	"testing"
	"time"
)

// SSO required: password sessions get ReauthRequired(sso), SSO sessions of the org pass, tokens pass
// only while the last SSO sign-in is recent; users the loader did not mark (owners, other domains) are untouched.
func TestDecideSSORequired(t *testing.T) {
	pol := OrgPolicy{SSORequired: true, SSOTokenReauthDays: 7}
	session := sessionUser(RoleAnalyst, false)
	session.Policies = map[uint32]OrgPolicy{org1: pol}

	d := Decide(session, StatsRead, siteRes(site))
	if d.Outcome != ReauthRequired || d.Method != "sso" || d.Reason != ReasonSSORequired {
		t.Fatalf("password session = %+v, want ReauthRequired(sso)", d)
	}
	other := session
	other.SSOOrgID = 99 // SSO session of another org's connection
	if d := Decide(other, StatsRead, siteRes(site)); d.Outcome != ReauthRequired {
		t.Errorf("foreign SSO session = %+v", d)
	}
	sso := session
	sso.SSOOrgID = org1
	if d := Decide(sso, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("SSO session = %+v, want allow", d)
	}

	pat := session
	pat.Cred = Credential{Type: CredPersonalToken, Scopes: []Permission{StatsRead}}
	pol.SSOLastLogin = time.Now().Add(-8 * 24 * time.Hour)
	pat.Policies = map[uint32]OrgPolicy{org1: pol}
	if d := Decide(pat, StatsRead, siteRes(site)); d.Outcome != Forbidden || d.Reason != ReasonSSORequired {
		t.Errorf("token after 8 days = %+v, want Forbidden(sso_required)", d)
	}
	pol.SSOLastLogin = time.Now().Add(-time.Hour)
	pat.Policies = map[uint32]OrgPolicy{org1: pol}
	if d := Decide(pat, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("token after a recent SSO sign-in = %+v", d)
	}

	owner := sessionUser(RoleOwner, false) // break-glass: the loader never marks owners
	owner.Policies = map[uint32]OrgPolicy{org1: {SSOTokenReauthDays: 7}}
	if d := Decide(owner, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("owner = %+v", d)
	}
}

// SEC-02: an AAL 2 that rests on one org's SSO connection (IdP evidence or its owner's "trust") satisfies only that
// org's "require two-step verification"; an adnek factor counts everywhere.
func TestDecideMFAScopedToSSOOrg(t *testing.T) {
	p := sessionUser(RoleAnalyst, false)
	p.Policies = map[uint32]OrgPolicy{org1: {MFARequired: true}}
	p.AAL, p.SSOOrgID, p.MFAOrgID = 2, 99, 99 // signed in through org 99's connection
	if d := Decide(p, StatsRead, siteRes(site)); d.Outcome != Forbidden || d.Reason != ReasonMFARequired {
		t.Fatalf("foreign SSO AAL 2 = %+v, want Forbidden(mfa_required)", d)
	}
	p.SSOOrgID, p.MFAOrgID = org1, org1
	if d := Decide(p, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("own org's SSO AAL 2 = %+v, want allow", d)
	}
	p.SSOOrgID, p.MFAOrgID = 99, 0 // stepped up with a passkey afterwards
	if d := Decide(p, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("adnek-factor AAL 2 = %+v, want allow", d)
	}
}
