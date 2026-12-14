package authz

import (
	"testing"
	"time"
)

// TestMCPPolicy: over MCP (Via = ViaMCP) mcp_enabled and the MCP scope ceiling apply to every credential type, not
// only OAuth (MCP concept bugs 1 to 3); the same credential on REST is not affected.
func TestMCPPolicy(t *testing.T) {
	all := []Permission{StatsRead, VisitsRead, AnnotationsWrite, SitesManage}
	creds := map[string]func() Principal{
		"personal": func() Principal {
			p := sessionUser(RoleOwner, false)
			p.OrgID, p.Cred = org1, Credential{Type: CredPersonalToken, Scopes: all}
			return p
		},
		"service": func() Principal {
			return Principal{Kind: KindServiceAccount, ServiceAccountID: 3, OrgID: org1,
				Cred:   Credential{Type: CredServiceToken, Scopes: all},
				Grants: Grants{Orgs: map[uint32]Membership{org1: {Role: RoleAdmin}}}}
		},
		"legacy": func() Principal {
			return Principal{Kind: KindServiceAccount, OrgID: org1, Cred: Credential{Type: CredLegacyToken, Scopes: all},
				Grants: Grants{Orgs: map[uint32]Membership{org1: {Role: RoleAdmin}}}}
		},
		"stdio": func() Principal {
			p := sessionUser(RoleOwner, false)
			p.OrgID, p.Cred = org1, Credential{Type: CredStdio, Scopes: all}
			return p
		},
		"oauth": func() Principal {
			p := sessionUser(RoleOwner, false)
			p.OrgID, p.Cred = org1, Credential{Type: CredOAuth, Scopes: []Permission{StatsRead, VisitsRead, AnnotationsWrite}}
			return p
		},
	}
	pol := func(enabled bool, ceiling ...Permission) map[uint32]OrgPolicy {
		return map[uint32]OrgPolicy{org1: {MCPEnabled: enabled, MCPScopeCeiling: ceiling}}
	}
	for name, mk := range creds {
		for _, tt := range []struct {
			name     string
			policies map[uint32]OrgPolicy
			perm     Permission
			allowed  bool
		}{
			{"default ceiling allows reports", pol(true, StatsRead), StatsRead, true},
			{"default ceiling allows site list", pol(true, StatsRead), SitesRead, true},
			{"default ceiling denies visitor data", pol(true, StatsRead), VisitsRead, false},
			{"default ceiling denies writes", pol(true, StatsRead), AnnotationsWrite, false},
			{"visitor data in the ceiling", pol(true, VisitsRead), VisitsRead, true},
			{"visits:read covers reports", pol(true, VisitsRead), StatsRead, true},
			{"config:write covers annotations", pol(true, StatsRead, ConfigWrite), AnnotationsWrite, true},
			{"config:write does not cover site settings", pol(true, StatsRead, ConfigWrite), SitesManage, false},
			{"mcp off", pol(false, StatsRead, VisitsRead), StatsRead, false},
			{"no policy loaded", nil, StatsRead, false},
		} {
			p := mk()
			p.Via, p.Policies = ViaMCP, tt.policies
			d := Decide(p, tt.perm, siteRes(site))
			if d.Allowed() != tt.allowed || (!tt.allowed && (d.Outcome != Forbidden || d.Reason != ReasonPolicy)) {
				t.Errorf("%s via MCP, %s: %+v, want allowed=%v (else Forbidden policy)", name, tt.name, d, tt.allowed)
			}
		}
		if name == "oauth" || name == "stdio" { // only ever used over MCP (OAuth: the policy applies on every audience)
			continue
		}
		// REST: the same credential is not bound by the MCP policy.
		p := mk()
		p.Policies = pol(false)
		if d := Decide(p, VisitsRead, siteRes(site)); !d.Allowed() {
			t.Errorf("%s on REST with MCP off: %+v", name, d)
		}
	}

	// The ceiling never widens: a token without the scope still lacks it (insufficient_scope), and the role still
	// decides (a viewer without the visitor data add-on gets visitor_data).
	p := creds["personal"]()
	p.Via, p.Policies, p.Cred.Scopes = ViaMCP, pol(true, VisitsRead), []Permission{StatsRead}
	if d := Decide(p, VisitsRead, siteRes(site)); d.Outcome != InsufficientScope {
		t.Errorf("scope missing, ceiling allows: %+v", d)
	}
	v := sessionUser(RoleViewer, false)
	v.OrgID, v.Via, v.Policies, v.Cred = org1, ViaMCP, pol(true, VisitsRead), Credential{Type: CredPersonalToken, Scopes: []Permission{VisitsRead}}
	if d := Decide(v, VisitsRead, siteRes(site)); d.Reason != ReasonVisitorData {
		t.Errorf("viewer without add-on: %+v", d)
	}
}

// TestPolicyChangeNeedsStepUp: changing the org policies (mcp_enabled and the MCP scope ceiling among them) is
// security:manage: owners only, browser session only, step-up within StepUpMaxAge (MCP concept §6.2).
func TestPolicyChangeNeedsStepUp(t *testing.T) {
	owner := sessionUser(RoleOwner, false)
	if d := Decide(owner, SecurityManage, Org(org1)); !d.Allowed() {
		t.Errorf("fresh owner session: %+v", d)
	}
	stale := owner
	stale.AuthTime = time.Now().Add(-StepUpMaxAge - time.Minute)
	if d := Decide(stale, SecurityManage, Org(org1)); d.Outcome != ReauthRequired {
		t.Errorf("owner without step-up: %+v", d)
	}
	if d := Decide(sessionUser(RoleAdmin, false), SecurityManage, Org(org1)); d.Reason != ReasonRole {
		t.Errorf("admin (ai:configure is not enough): %+v", d)
	}
	pat := owner
	pat.OrgID, pat.Cred = org1, Credential{Type: CredPersonalToken, Scopes: []Permission{SecurityManage}}
	if d := Decide(pat, SecurityManage, Org(org1)); d.Reason != ReasonSessionRequired {
		t.Errorf("owner token: %+v", d)
	}
}
