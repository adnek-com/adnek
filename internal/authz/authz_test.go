package authz

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite testdata/matrix.golden")

const (
	org1  = uint32(1)
	site  = uint32(10) // site of org 1 with a grant
	other = uint32(11) // site of org 1 without a grant
)

func siteRes(id uint32) Resource { return Site(org1, id, true) }

func resFor(r row) Resource {
	if r.level == LevelSite {
		return siteRes(site)
	}
	return Org(org1)
}

func sessionUser(role OrgRole, visitorData bool) Principal {
	return Principal{
		Kind: KindUser, UserID: 7, Cred: Credential{Type: CredSession}, AAL: 2, AuthTime: time.Now(),
		Grants: Grants{Orgs: map[uint32]Membership{org1: {Role: role, VisitorData: visitorData}}},
	}
}

func siteUser(sr SiteRole, visitorData bool) Principal {
	p := sessionUser(RoleMember, false)
	p.Grants.Sites = map[uint32]SiteGrant{site: {OrgID: org1, Role: sr, VisitorData: visitorData}}
	return p
}

func mark(p func(bool) Principal, perm Permission, r Resource) string {
	switch {
	case Decide(p(false), perm, r).Allowed():
		return "✓"
	case Decide(p(true), perm, r).Allowed():
		return "(v)"
	}
	return "–"
}

// renderMatrix computes the §3.2 matrix through Decide (not by reading the table), in the doc's format.
func renderMatrix() string {
	var b strings.Builder
	b.WriteString("| Permission | Level | O | A | An | V | M | B | SA | SAn | SV | OAuth |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, r := range matrix {
		var cells []string
		for _, role := range OrgRoles {
			cells = append(cells, mark(func(v bool) Principal { return sessionUser(role, v) }, r.perm, resFor(r)))
		}
		for _, sr := range SiteRoles {
			if r.level == LevelOrg { // site roles never apply at org level
				cells = append(cells, "–")
				continue
			}
			cells = append(cells, mark(func(v bool) Principal { return siteUser(sr, v) }, r.perm, resFor(r)))
		}
		oauth := sessionUser(RoleOwner, false)
		oauth.OrgID = org1
		oauth.Cred = Credential{Type: CredOAuth, Scopes: []Permission{r.perm}}
		oauth.Policies = map[uint32]OrgPolicy{org1: {MCPEnabled: true, MCPScopeCeiling: []Permission{r.perm}}}
		cells = append(cells, map[bool]string{true: "✓", false: "–"}[Decide(oauth, r.perm, resFor(r)).Allowed()])
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", r.perm, r.level, strings.Join(cells, " | "))
	}
	return b.String()
}

func TestMatrixGolden(t *testing.T) {
	got := renderMatrix()
	const path = "testdata/matrix.golden"
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("matrix drifted from %s (run go test ./internal/authz -update and review):\n%s", path, got)
	}

	// docs/sso-and-users.md › Permission matrix must show the same cells (its rows add a Meaning column).
	doc, err := os.ReadFile("../../docs/sso-and-users.md")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(got, "\n") {
		if strings.HasPrefix(line, "| `") && !strings.Contains(string(doc), strings.TrimSuffix(line, "|")) {
			t.Errorf("docs/sso-and-users.md permission matrix drifted, expected a row starting with:\n%s", line)
		}
	}
}

func TestSiteRolesOnlyOnGrantedSite(t *testing.T) {
	for _, sr := range SiteRoles {
		for _, r := range matrix {
			if r.level != LevelSite {
				continue
			}
			if d := Decide(siteUser(sr, true), r.perm, siteRes(other)); d.Outcome != NotFound {
				t.Errorf("%s on other site, %s = %+v, want NotFound", sr, r.perm, d)
			}
		}
	}
	// Org roles apply to every site of the org.
	for _, role := range OrgRoles {
		for _, r := range matrix {
			a := Decide(sessionUser(role, true), r.perm, siteRes(site)).Allowed()
			b := Decide(sessionUser(role, true), r.perm, siteRes(other)).Allowed()
			if a != b {
				t.Errorf("%s %s differs between sites", role, r.perm)
			}
		}
	}
	// A grant row for a site of another org is ignored.
	p := sessionUser(RoleMember, false)
	p.Grants.Sites = map[uint32]SiteGrant{site: {OrgID: 2, Role: SiteRoleAdmin}}
	if d := Decide(p, StatsRead, siteRes(site)); d.Outcome != NotFound {
		t.Errorf("foreign grant = %+v", d)
	}
}

func allScopes() []Permission {
	out := []Permission{ConfigWrite}
	for _, r := range matrix {
		out = append(out, r.perm)
	}
	return out
}

func TestCredentialIntersection(t *testing.T) {
	// Every scope × role × permission: a PAT is allowed exactly when the role and the scope both allow.
	for _, role := range OrgRoles {
		for _, scope := range allScopes() {
			for _, r := range matrix {
				if intrinsic[r.perm] != 0 {
					continue // session only
				}
				pat := sessionUser(role, true)
				pat.OrgID = org1
				pat.Cred = Credential{Type: CredPersonalToken, Scopes: []Permission{scope}}
				roleOK := Decide(sessionUser(role, true), r.perm, resFor(r)).Allowed()
				got := Decide(pat, r.perm, resFor(r))
				if got.Allowed() != (roleOK && Covers([]Permission{scope}, r.perm)) {
					t.Errorf("%s scope %s perm %s = %+v", role, scope, r.perm, got)
				}
				if roleOK && !got.Allowed() && (got.Outcome != InsufficientScope || !slices.Equal(got.Scopes, []Permission{r.perm})) {
					t.Errorf("%s scope %s perm %s: want InsufficientScope, got %+v", role, scope, r.perm, got)
				}
			}
		}
	}

	pat := func(role OrgRole, scopes ...Permission) Principal {
		p := sessionUser(role, false)
		p.OrgID, p.Cred = org1, Credential{Type: CredPersonalToken, Scopes: scopes}
		return p
	}
	removed := pat(RoleOwner, StatsRead)
	removed.Grants.Orgs = nil
	restricted := pat(RoleOwner, StatsRead)
	restricted.Cred.SiteIDs = []uint32{other}
	restrictedAdmin := pat(RoleAdmin, MembersManage, OrgManage, ConfigWrite, MembersRead)
	restrictedAdmin.Cred.SiteIDs = []uint32{other}
	mfa := pat(RoleOwner, StatsRead)
	mfa.AAL = 1
	mfa.Policies = map[uint32]OrgPolicy{org1: {MFARequired: true}}
	tests := []struct {
		name string
		p    Principal
		perm Permission
		r    Resource
		want Outcome
		why  string
	}{
		{"hierarchy visits covers stats", pat(RoleOwner, VisitsRead), StatsRead, siteRes(site), Allow, ""},
		{"hierarchy stats covers sites", pat(RoleViewer, StatsRead), SitesRead, siteRes(site), Allow, ""},
		{"stats does not cover visits", pat(RoleOwner, StatsRead), VisitsRead, siteRes(site), InsufficientScope, ""},
		{"bundle covers goals", pat(RoleAnalyst, ConfigWrite), GoalsWrite, siteRes(site), Allow, ""},
		{"bundle excludes shares", pat(RoleAnalyst, ConfigWrite), SharesManage, siteRes(site), InsufficientScope, ""},
		{"bundle excludes alerts", pat(RoleAnalyst, ConfigWrite), AlertsWrite, siteRes(site), InsufficientScope, ""},
		{"any scope implies org:read", pat(RoleViewer, StatsRead), OrgRead, Org(org1), Allow, ""},
		{"downgraded user narrows token", pat(RoleViewer, ConfigWrite), GoalsWrite, siteRes(site), Forbidden, ReasonRole},
		{"ingest-only token", pat(RoleAdmin, IngestWrite), StatsRead, siteRes(site), InsufficientScope, ""},
		{"token of other org", pat(RoleOwner, StatsRead), StatsRead, Site(2, 20, true), NotFound, ""},
		{"removed member", removed, StatsRead, siteRes(site), NotFound, ""},
		{"site outside site_ids", restricted, StatsRead, siteRes(site), NotFound, ""},
		// API-1/TEN-1/TEN-3: a site-restricted credential reads the org but changes nothing org-wide.
		{"site_ids: org read", restrictedAdmin, MembersRead, Org(org1), Allow, ""},
		{"site_ids: grant site access", restrictedAdmin, MembersManage, Org(org1), Forbidden, ReasonSiteRestricted},
		{"site_ids: data export", restrictedAdmin, OrgManage, Org(org1), Forbidden, ReasonSiteRestricted},
		{"site_ids: calculated metric", restrictedAdmin, GoalsWrite, Org(org1), Forbidden, ReasonSiteRestricted},
		{"site_ids: own site write", restrictedAdmin, GoalsWrite, Site(org1, other, true), Allow, ""},
		{"org MFA blocks PAT of user without second factor", mfa, StatsRead, siteRes(site), Forbidden, ReasonMFARequired},
	}
	for _, tt := range tests {
		d := Decide(tt.p, tt.perm, tt.r)
		if d.Outcome != tt.want || d.Reason != tt.why {
			t.Errorf("%s: %+v, want %d %q", tt.name, d, tt.want, tt.why)
		}
	}
}

func TestSessionOnly(t *testing.T) {
	creds := []Credential{
		{Type: CredPersonalToken, Scopes: allScopes()},
		{Type: CredServiceToken, Scopes: allScopes()},
		{Type: CredOAuth, Scopes: allScopes()},
		{Type: CredLegacyToken, Scopes: allScopes()},
	}
	for _, c := range creds {
		p := sessionUser(RoleOwner, true)
		p.OrgID, p.Cred = org1, c
		// Operations: POST /me/passkeys, PATCH /me, POST /me/tokens (account), service account tokens, PUT policies.
		for _, d := range []Decision{
			DecideAccount(p, Sensitive),
			DecideAccount(p, SessionOnly),
			Decide(p, ServiceAccountsManage, Org(org1), Sensitive),
			Decide(p, SecurityManage, Org(org1)),
			Decide(p, OrgDelete, Org(org1)),
			Decide(p, MembersManage, Org(org1), SessionOnly),
		} {
			if d.Outcome != Forbidden || d.Reason != ReasonSessionRequired {
				t.Errorf("%s: %+v, want session_required", c.Type, d)
			}
		}
		if d := DecideAccount(p); !d.Allowed() { // GET /me accepts tokens
			t.Errorf("%s GET /me: %+v", c.Type, d)
		}
	}

	s := sessionUser(RoleOwner, false)
	if d := Decide(s, SecurityManage, Org(org1)); !d.Allowed() {
		t.Errorf("fresh session: %+v", d)
	}
	s.AuthTime = time.Now().Add(-StepUpMaxAge - time.Minute)
	for _, d := range []Decision{Decide(s, SecurityManage, Org(org1)), Decide(s, TokensManage, Org(org1), Sensitive), DecideAccount(s, Sensitive)} {
		if d.Outcome != ReauthRequired || d.Method != "any" {
			t.Errorf("stale session: %+v, want ReauthRequired", d)
		}
	}
	if d := Decide(s, TokensManage, Org(org1), SessionOnly); !d.Allowed() {
		t.Errorf("session-only, not sensitive: %+v", d)
	}
}

func TestDecideRules(t *testing.T) {
	analyst := sessionUser(RoleAnalyst, false)
	if d := Decide(analyst, VisitsRead, siteRes(site)); d.Reason != ReasonVisitorData {
		t.Errorf("analyst without add-on: %+v", d)
	}
	if d := Decide(sessionUser(RoleAnalyst, true), VisitsRead, Site(org1, site, false)); d.Reason != ReasonVisitorData {
		t.Errorf("visitor log off: %+v", d)
	}
	if d := Decide(analyst, MembersManage, Org(org1)); d.Outcome != Forbidden || d.Reason != ReasonRole {
		t.Errorf("readable org, missing role: %+v", d)
	}
	if d := Decide(sessionUser(RoleBilling, false), StatsRead, siteRes(site)); d.Outcome != NotFound {
		t.Errorf("billing on site: %+v", d)
	}
	if d := Decide(analyst, StatsRead, Site(2, 20, true)); d.Outcome != NotFound {
		t.Errorf("session user without membership: %+v", d)
	}
	if d := Decide(analyst, Permission("bogus:perm"), Org(org1)); d.Allowed() {
		t.Errorf("unknown permission allowed")
	}

	oauth := func(scopes ...Permission) Principal {
		p := sessionUser(RoleOwner, false)
		p.OrgID, p.Cred = org1, Credential{Type: CredOAuth, Scopes: scopes}
		p.Policies = map[uint32]OrgPolicy{org1: {MCPEnabled: true, MCPScopeCeiling: []Permission{StatsRead}}}
		return p
	}
	for _, tt := range []struct {
		p    Principal
		perm Permission
		why  string
	}{
		{oauth(ConfigWrite), GoalsWrite, ReasonPolicy},    // not in the MCP ceiling
		{oauth(VisitsRead), VisitsRead, ReasonPolicy},     // not in the MCP ceiling
		{oauth(MembersRead), MembersRead, ReasonPolicy},   // never via OAuth
		{oauth(IngestWrite), IngestWrite, ReasonPolicy},   // never via OAuth
		{oauth(SharesManage), SharesManage, ReasonPolicy}, // never via OAuth
		{oauth(PrivacyGDPR), PrivacyGDPR, ReasonPolicy},   // never via OAuth
		{oauth(StatsRead), StatsRead, ""},                 // allowed
		{oauth(VisitsRead), StatsRead, ""},                // hierarchy
		{oauth(StatsRead), SitesManage, ReasonPolicy},     // not grantable
		{oauth(AnnotationsWrite), AnnotationsWrite, ReasonPolicy},
	} {
		if d := Decide(tt.p, tt.perm, siteRes(site)); d.Reason != tt.why || (tt.why == "") != d.Allowed() {
			t.Errorf("oauth %v %s: %+v, want %q", tt.p.Cred.Scopes, tt.perm, d, tt.why)
		}
	}
	assistant := sessionUser(RoleOwner, false)
	assistant.Cred = Credential{Type: CredAssistant, Scopes: []Permission{StatsRead}}
	if d := Decide(assistant, StatsRead, siteRes(site)); d.Reason != ReasonPolicy {
		t.Errorf("assistant with AI off: %+v", d)
	}

	// Org session timeouts apply per org.
	idle := sessionUser(RoleOwner, false)
	idle.Policies = map[uint32]OrgPolicy{org1: {SessionIdleMinutes: 15, SessionMaxHours: 336}}
	idle.OrgActivity = map[uint32]time.Time{org1: time.Now().Add(-16 * time.Minute)}
	if d := Decide(idle, StatsRead, siteRes(site)); d.Outcome != ReauthRequired {
		t.Errorf("org idle: %+v", d)
	}
	idle.OrgActivity[org1] = time.Now()
	if d := Decide(idle, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("org active: %+v", d)
	}
	idle.Policies[org1] = OrgPolicy{SessionMaxHours: 1}
	idle.AuthTime = time.Now().Add(-2 * time.Hour)
	if d := Decide(idle, StatsRead, siteRes(site)); d.Outcome != ReauthRequired {
		t.Errorf("org absolute: %+v", d)
	}

	// Service accounts are not users: org MFA does not apply.
	sa := Principal{Kind: KindServiceAccount, ServiceAccountID: 3, OrgID: org1,
		Cred:     Credential{Type: CredServiceToken, Scopes: []Permission{StatsRead}},
		Grants:   Grants{Orgs: map[uint32]Membership{org1: {Role: RoleViewer}}},
		Policies: map[uint32]OrgPolicy{org1: {MFARequired: true}}}
	if d := Decide(sa, StatsRead, siteRes(site)); !d.Allowed() {
		t.Errorf("service account: %+v", d)
	}

	if d := Decide(Principal{Kind: KindStaff, StaffPrincipal: "x"}, StatsRead, siteRes(site)); d.Outcome != NotFound {
		t.Errorf("staff: %+v", d)
	}
	if d := Decide(Principal{Kind: KindSystem}, OrgDelete, Org(org1)); !d.Allowed() {
		t.Errorf("system: %+v", d)
	}
	if got := SitesWith(analyst, StatsRead, []Resource{siteRes(site), Site(2, 20, true)}); !slices.Equal(got, []uint32{site}) {
		t.Errorf("SitesWith = %v", got)
	}
}

func TestCanAssign(t *testing.T) {
	for _, tt := range []struct {
		actor, target OrgRole
		want          bool
	}{
		{RoleOwner, RoleOwner, true}, {RoleOwner, RoleBilling, true},
		{RoleAdmin, RoleOwner, false}, {RoleAdmin, RoleBilling, false}, {RoleAdmin, RoleAdmin, true},
		{RoleAdmin, RoleAnalyst, true}, {RoleAnalyst, RoleAdmin, false}, {RoleViewer, RoleMember, true},
		{RoleBilling, RoleViewer, false}, {RoleAdmin, "root", false},
	} {
		if got := CanAssign(tt.actor, tt.target); got != tt.want {
			t.Errorf("CanAssign(%s, %s) = %v", tt.actor, tt.target, got)
		}
	}
}

func TestScopes(t *testing.T) {
	if got := MapLegacyScopes([]string{"ingest"}); !slices.Equal(got, []Permission{IngestWrite}) {
		t.Errorf("ingest = %v", got)
	}
	if got := MapLegacyScopes([]string{"read:stats", "read:stats", "nope"}); !slices.Equal(got, []Permission{StatsRead}) {
		t.Errorf("read:stats = %v", got)
	}
	if got := MapLegacyScopes([]string{"write:config", "read:visits"}); !slices.Equal(got, []Permission{ConfigWrite, VisitsRead}) {
		t.Errorf("write:config = %v", got)
	}
	admin := MapLegacyScopes([]string{"admin"})
	if !slices.Contains(admin, MembersManage) || slices.Contains(admin, SecurityManage) || slices.Contains(admin, OrgDelete) {
		t.Errorf("admin = %v", admin)
	}
	if _, err := ParseScopes([]string{"stats:read", "admin"}); err == nil {
		t.Error("legacy scope accepted by ParseScopes")
	}
	if got, err := ParseScopes([]string{"config:write", " stats:read", "config:write"}); err != nil || len(got) != 2 {
		t.Errorf("ParseScopes = %v, %v", got, err)
	}
	if !HeldBy(RoleAnalyst.Permissions(false), ConfigWrite) || HeldBy(RoleViewer.Permissions(true), ConfigWrite) {
		t.Error("HeldBy(config:write)")
	}
	if HeldBy(RoleAnalyst.Permissions(false), VisitsRead) || !HeldBy(RoleAnalyst.Permissions(true), VisitsRead) {
		t.Error("HeldBy(visits:read)")
	}
	if Covers(nil, OrgRead) {
		t.Error("no scopes cover org:read")
	}
}

// TestDecideInstance: only an instance admin's browser session reaches the instance surface; org roles, tokens,
// OAuth clients and service accounts never do, and they cannot tell it exists (NotFound).
func TestDecideInstance(t *testing.T) {
	admin := func(cred CredType) Principal {
		p := sessionUser(RoleOwner, true)
		p.InstanceAdmin, p.Cred = true, Credential{Type: cred, Scopes: allScopes()}
		return p
	}
	sa := Principal{Kind: KindServiceAccount, ServiceAccountID: 1, OrgID: org1, InstanceAdmin: true,
		Cred: Credential{Type: CredServiceToken, Scopes: allScopes()}, Grants: Grants{Orgs: map[uint32]Membership{org1: {Role: RoleAdmin}}}}
	tests := []struct {
		name string
		p    Principal
		want Outcome
	}{
		{"instance admin session", admin(CredSession), Allow},
		{"org owner session", sessionUser(RoleOwner, true), NotFound},
		{"instance admin PAT", admin(CredPersonalToken), NotFound},
		{"instance admin OAuth", admin(CredOAuth), NotFound},
		{"service account", sa, NotFound},
		{"system", Principal{Kind: KindSystem, InstanceAdmin: true}, NotFound},
	}
	for _, tt := range tests {
		if d := DecideInstance(tt.p); d.Outcome != tt.want || d.Perm != InstanceAdmin {
			t.Errorf("%s = %+v, want %v", tt.name, d, tt.want)
		}
	}
	for _, r := range matrix { // instance:admin is no role permission and no scope
		if r.perm == InstanceAdmin {
			t.Fatal("instance:admin must not be in the role matrix")
		}
	}
}

// IAM-8: the held-permission helpers iam, oauth and approval use instead of comparing roles.
func TestHeldAndHolds(t *testing.T) {
	g := Grants{Orgs: map[uint32]Membership{org1: {Role: RoleViewer}},
		Sites: map[uint32]SiteGrant{site: {OrgID: org1, Role: SiteRoleAdmin}, 99: {OrgID: 2, Role: SiteRoleAdmin}}}
	held := Held(g, org1)
	if !slices.Contains(held, StatsRead) || !slices.Contains(held, SitesManage) || slices.Contains(held, MembersManage) {
		t.Errorf("Held = %v", held)
	}
	if Held(g, 2) != nil {
		t.Error("Held without a membership")
	}
	if !(Membership{Role: RoleAdmin}).Holds(MembersManage) || (Membership{Role: RoleAnalyst}).Holds(MembersManage) ||
		(Membership{}).Holds(OrgRead) || (Membership{Role: RoleViewer}).Holds(VisitsRead) || !(Membership{Role: RoleViewer, VisitorData: true}).Holds(VisitsRead) {
		t.Error("Holds")
	}
	if !CanAssign(RoleOwner, RoleOwner) || CanAssign(RoleAdmin, RoleOwner) { // mayManage and MayDecide rely on it
		t.Error("only owners make owners")
	}
}
