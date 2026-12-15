package authz

import (
	"testing"
	"time"
)

// TestApprovedChangeIntersection: an approved MCP change runs as the approver with the requester on top (Agent): only
// what both may do, the requester under its MCP policy, and never a session-only or sensitive operation.
func TestApprovedChangeIntersection(t *testing.T) {
	ceiling := map[uint32]OrgPolicy{org1: {MCPEnabled: true, MCPScopeCeiling: []Permission{StatsRead, ConfigWrite, SitesCreate}}}
	agent := func(role OrgRole, scopes ...Permission) *Principal {
		return &Principal{Kind: KindServiceAccount, ServiceAccountID: 5, OrgID: org1, Via: ViaMCP,
			Cred:   Credential{Type: CredServiceToken, ID: 9, Scopes: scopes},
			Grants: Grants{Orgs: map[uint32]Membership{org1: {Role: role}}}, Policies: ceiling}
	}
	approver := func(role OrgRole) Principal {
		p := sessionUser(role, false)
		p.Policies, p.AuthTime = ceiling, time.Now()
		return p
	}
	run := func(a Principal, ag *Principal) Principal { a.Agent = ag; return a }
	for _, c := range []struct {
		name  string
		p     Principal
		perm  Permission
		r     Resource
		allow bool
	}{
		{"both hold it", run(approver(RoleOwner), agent(RoleAnalyst, GoalsWrite)), GoalsWrite, siteRes(1), true},
		{"the agent's role lacks it", run(approver(RoleOwner), agent(RoleAnalyst, StatsRead)), SitesCreate, Org(org1), false},
		{"the agent's token lacks it", run(approver(RoleOwner), agent(RoleAdmin, StatsRead)), GoalsWrite, siteRes(1), false},
		{"the approver lacks it", run(approver(RoleViewer), agent(RoleAdmin, GoalsWrite)), GoalsWrite, siteRes(1), false},
		{"outside the MCP ceiling", run(approver(RoleOwner), agent(RoleAdmin, SegmentsWrite, DashboardsWrite, AlertsWrite)), AlertsWrite, siteRes(1), false},
		{"session only", run(approver(RoleOwner), agent(RoleAdmin, MembersManage)), MembersManage, Org(org1), false},
		{"sensitive", run(approver(RoleOwner), agent(RoleAdmin, SecurityManage)), SecurityManage, Org(org1), false},
	} {
		if d := Decide(c.p, c.perm, c.r); d.Allowed() != c.allow {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
}

// TestOAuthGrantableMCP: sites:create, sites:manage, sites:delete, alerts:write, members:read, members:invite and audit:read can be granted to
// OAuth clients of /mcp only (MCP concept §6.5), still capped by the org's MCP scope ceiling.
func TestOAuthGrantableMCP(t *testing.T) {
	for _, perm := range []Permission{SitesCreate, SitesManage, SitesDelete, AlertsWrite, MembersRead, MembersInvite, AuditRead} {
		p := sessionUser(RoleOwner, false)
		p.OrgID, p.Cred = org1, Credential{Type: CredOAuth, Scopes: []Permission{perm}}
		p.Policies = map[uint32]OrgPolicy{org1: {MCPEnabled: true, MCPScopeCeiling: []Permission{perm}}}
		r := Org(org1)
		if perm == SitesManage || perm == SitesDelete || perm == AlertsWrite {
			r = siteRes(1)
		}
		if d := Decide(p, perm, r); d.Allowed() || d.Reason != ReasonPolicy {
			t.Errorf("%s over /api/v1: %+v", perm, d)
		}
		p.Via = ViaMCP
		if d := Decide(p, perm, r); !d.Allowed() {
			t.Errorf("%s over /mcp: %+v", perm, d)
		}
		p.Policies[org1] = OrgPolicy{MCPEnabled: true, MCPScopeCeiling: []Permission{StatsRead}}
		if d := Decide(p, perm, r); d.Allowed() || d.Reason != ReasonPolicy {
			t.Errorf("%s over /mcp outside the ceiling: %+v", perm, d)
		}
	}
	for _, perm := range []Permission{SharesManage, IngestWrite, MembersManage, TokensManage} {
		if OAuthGrantableMCP(perm) {
			t.Errorf("%s grantable over /mcp", perm)
		}
	}
}
