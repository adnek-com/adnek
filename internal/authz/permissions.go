// Package authz is adnek's single authorization policy: permissions, the fixed role table,
// the scope hierarchy, the Principal and Decide. Pure functions; grants and policies travel in the Principal.
// internal/auth (authentication) imports authz, never the reverse.
package authz

import (
	"fmt"
	"slices"
	"strings"
)

// Permission is a "resource:action" string. Token and OAuth scopes use the same strings (§3.3).
type Permission string

// Permissions of the §3.2 matrix.
const (
	OrgRead        Permission = "org:read"
	OrgManage      Permission = "org:manage"
	OrgDelete      Permission = "org:delete"
	SecurityManage Permission = "security:manage"
	MembersRead    Permission = "members:read"
	MembersManage  Permission = "members:manage"
	// MembersInvite asks for an invitation over MCP (invite_member, MCP concept §11 P4). It never invites by itself: a
	// person with members:manage approves it in adnek, and adnek sends the email. members:manage implies it.
	MembersInvite         Permission = "members:invite"
	ServiceAccountsManage Permission = "service_accounts:manage"
	TokensManage          Permission = "tokens:manage"
	AuditRead             Permission = "audit:read"
	BillingRead           Permission = "billing:read"
	BillingManage         Permission = "billing:manage"
	AIUse                 Permission = "ai:use"
	AIConfigure           Permission = "ai:configure"
	MCPConnect            Permission = "mcp:connect"
	SitesCreate           Permission = "sites:create"
	SitesRead             Permission = "sites:read"
	SitesManage           Permission = "sites:manage"
	SitesDelete           Permission = "sites:delete"
	StatsRead             Permission = "stats:read"
	VisitsRead            Permission = "visits:read"
	GoalsWrite            Permission = "goals:write"
	FunnelsWrite          Permission = "funnels:write"
	SegmentsWrite         Permission = "segments:write"
	DashboardsWrite       Permission = "dashboards:write"
	SharesManage          Permission = "shares:manage"
	AnnotationsWrite      Permission = "annotations:write"
	AlertsWrite           Permission = "alerts:write"
	IngestWrite           Permission = "ingest:write"
	PrivacyGDPR           Permission = "privacy:gdpr"
	// EmbedMint lets a service token mint embed tokens (adke_) for the embed profiles of a site (MCP concept §6.6).
	EmbedMint Permission = "embed:mint"
)

// ConfigWrite is a bundle scope (§3.3 rule 1), not a role permission.
const ConfigWrite Permission = "config:write"

// InstanceAdmin names the instance-admin surface (DecideInstance). It is neither a role permission nor a token
// scope: only users.is_instance_admin with a browser session holds it.
const InstanceAdmin Permission = "instance:admin"

// Level says whether a permission applies to the org or to one site.
type Level uint8

// Levels.
const (
	LevelOrg Level = iota
	LevelSite
)

func (l Level) String() string {
	if l == LevelSite {
		return "site"
	}
	return "org"
}

// OrgRole is the role of a membership or service account.
type OrgRole string

// Org roles (§3.1). Service accounts can hold Admin, Analyst, Viewer or Member.
const (
	RoleOwner   OrgRole = "owner"
	RoleAdmin   OrgRole = "admin"
	RoleAnalyst OrgRole = "analyst"
	RoleViewer  OrgRole = "viewer"
	RoleMember  OrgRole = "member"
	RoleBilling OrgRole = "billing"
)

// SiteRole is the role of a site grant. The values match site_grants.role.
type SiteRole string

// Site roles (§3.1).
const (
	SiteRoleAdmin   SiteRole = "site_admin"
	SiteRoleAnalyst SiteRole = "analyst"
	SiteRoleViewer  SiteRole = "viewer"
)

// OrgRoles and SiteRoles list the built-in roles in matrix column order.
var (
	OrgRoles  = []OrgRole{RoleOwner, RoleAdmin, RoleAnalyst, RoleViewer, RoleMember, RoleBilling}
	SiteRoles = []SiteRole{SiteRoleAdmin, SiteRoleAnalyst, SiteRoleViewer}
)

type cell uint8

const (
	no  cell = iota // –
	yes             // ✓
	vd              // (v): only with the visitor data add-on
)

// row is one line of the §3.2 matrix. cells are in column order O A An V M B SA SAn SV.
type row struct {
	perm  Permission
	level Level
	cells [9]cell
	oauth bool // may be granted to OAuth clients
	// oauthMCP: may be granted to OAuth clients of the /mcp audience only (MCP concept §6.5): reached only through MCP
	// tools, unticked at consent, obtained by a step-up, capped by the org's MCP scope ceiling.
	oauthMCP bool
}

// matrix is the single source of the role table. testdata/matrix.golden and the doc table are checked against it.
var matrix = []row{
	{OrgRead, LevelOrg, [9]cell{yes, yes, yes, yes, yes, yes, no, no, no}, true, false},
	{OrgManage, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{OrgDelete, LevelOrg, [9]cell{yes, no, no, no, no, no, no, no, no}, false, false},
	{SecurityManage, LevelOrg, [9]cell{yes, no, no, no, no, no, no, no, no}, false, false},
	{MembersRead, LevelOrg, [9]cell{yes, yes, no, no, no, yes, no, no, no}, false, true},
	{MembersManage, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{MembersInvite, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, true}, // MCP: invite_member (T2)
	{ServiceAccountsManage, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{TokensManage, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{AuditRead, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, true},
	{BillingRead, LevelOrg, [9]cell{yes, yes, no, no, no, yes, no, no, no}, false, false},
	{BillingManage, LevelOrg, [9]cell{yes, no, no, no, no, yes, no, no, no}, false, false},
	{AIUse, LevelOrg, [9]cell{yes, yes, yes, yes, yes, no, no, no, no}, false, false},
	{AIConfigure, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{MCPConnect, LevelOrg, [9]cell{yes, yes, yes, yes, yes, no, no, no, no}, false, false},
	{SitesCreate, LevelOrg, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, true},
	{SitesRead, LevelSite, [9]cell{yes, yes, yes, yes, no, no, yes, yes, yes}, true, false},
	{SitesManage, LevelSite, [9]cell{yes, yes, no, no, no, no, yes, no, no}, false, true},
	{SitesDelete, LevelSite, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, true}, // MCP: delete_site (trash, T2)
	{StatsRead, LevelSite, [9]cell{yes, yes, yes, yes, no, no, yes, yes, yes}, true, false},
	{VisitsRead, LevelSite, [9]cell{yes, yes, vd, vd, no, no, yes, vd, vd}, true, false},
	{GoalsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, true, false},
	{FunnelsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, true, false},
	{SegmentsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, true, false},
	{DashboardsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, true, false},
	{SharesManage, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, false, false},
	{AnnotationsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, true, false},
	{AlertsWrite, LevelSite, [9]cell{yes, yes, yes, no, no, no, yes, yes, no}, false, true},
	{IngestWrite, LevelSite, [9]cell{yes, yes, no, no, no, no, yes, no, no}, false, false},
	{PrivacyGDPR, LevelSite, [9]cell{yes, yes, no, no, no, no, no, no, no}, false, false},
	{EmbedMint, LevelSite, [9]cell{yes, yes, no, no, no, no, yes, no, no}, false, false}, // service tokens only (iam, api)
}

// readOnly are the permissions that change nothing (or only use a feature): org-level ones stay open to credentials
// restricted to some sites (Decide), their denials are not audited and OAuth consent may tick them by default.
var readOnly = []Permission{OrgRead, MembersRead, AuditRead, BillingRead, SitesRead, StatsRead, VisitsRead, AIUse, MCPConnect}

// Writes reports whether perm changes something or manages settings: every permission but the read-only ones (the
// config:write bundle included). Never classify a permission by its name.
func Writes(p Permission) bool { return !slices.Contains(readOnly, p) }

func lookup(p Permission) (row, bool) {
	i := slices.IndexFunc(matrix, func(r row) bool { return r.perm == p })
	if i < 0 {
		return row{}, false
	}
	return matrix[i], true
}

func (r OrgRole) col() int { return slices.Index(OrgRoles, r) }

func (r SiteRole) col() int {
	if i := slices.Index(SiteRoles, r); i >= 0 {
		return 6 + i
	}
	return -1
}

// Valid reports whether r is a built-in org role.
func (r OrgRole) Valid() bool { return r.col() >= 0 }

// Valid reports whether r is a built-in site role.
func (r SiteRole) Valid() bool { return r.col() >= 0 }

// cellAt reports whether column col grants the row (granted) and whether it would with the visitor data add-on.
func (r row) cellAt(col int, visitorData bool) (granted, needsVisitorData bool) {
	if col < 0 {
		return false, false
	}
	c := r.cells[col]
	return c == yes || (c == vd && visitorData), c == vd && !visitorData
}

func permissionsOf(col int, visitorData bool, level Level) []Permission {
	var out []Permission
	for _, r := range matrix {
		if ok, _ := r.cellAt(col, visitorData); ok && (level == LevelOrg || r.level == LevelSite) {
			out = append(out, r.perm)
		}
	}
	return out
}

// Permissions returns what the org role grants (site-level permissions apply to every site of the org).
func (r OrgRole) Permissions(visitorData bool) []Permission {
	return permissionsOf(r.col(), visitorData, LevelOrg)
}

// Permissions returns what the site role grants on its site.
func (r SiteRole) Permissions(visitorData bool) []Permission {
	return permissionsOf(r.col(), visitorData, LevelSite)
}

// CanAssign reports whether an actor with org role actor may give target to someone (§3.2 hierarchy):
// only roles whose permissions are a subset of the actor's own. Owners can assign everything; Admins
// cannot create Owners or Billing.
func CanAssign(actor, target OrgRole) bool {
	if !actor.Valid() || !target.Valid() {
		return false
	}
	have := actor.Permissions(true)
	for _, p := range target.Permissions(true) {
		if !slices.Contains(have, p) {
			return false
		}
	}
	return true
}

// OAuthGrantable reports whether a scope may be granted to OAuth clients (§3.3 rule 3).
func OAuthGrantable(p Permission) bool {
	if p == ConfigWrite {
		return true
	}
	r, ok := lookup(p)
	return ok && r.oauth
}

// OAuthGrantableMCP reports whether a scope may be granted to OAuth clients of the /mcp audience: every
// OAuthGrantable scope plus sites:create, sites:manage, sites:delete, alerts:write, members:read, members:invite and
// audit:read (MCP concept §6.5; sites:delete for delete_site, which only moves a site to the trash after a person's
// approval; members:invite for invite_member, which only asks a person with members:manage to invite someone).
func OAuthGrantableMCP(p Permission) bool {
	r, ok := lookup(p)
	return OAuthGrantable(p) || ok && r.oauthMCP
}

// MCPCeilingAreas are the permissions an org's MCP scope ceiling may list (MCP concept §6.2), one or two per area of
// the UI: reports, visitor data, configuration, set up websites, delete websites, alerts & webhooks, organization state,
// invite members. An agent's token scopes must be covered by them too: agents are MCP-only, so nothing else could ever
// be used.
var MCPCeilingAreas = []Permission{StatsRead, VisitsRead, ConfigWrite, SitesCreate, SitesManage, SitesDelete, AlertsWrite, MembersRead,
	AuditRead, MembersInvite}

// implies lists the direct children of the scope hierarchy (§3.3 rule 2).
var implies = map[Permission][]Permission{
	VisitsRead:    {StatsRead},
	StatsRead:     {SitesRead},
	ConfigWrite:   {GoalsWrite, FunnelsWrite, SegmentsWrite, DashboardsWrite, AnnotationsWrite},
	MembersManage: {MembersInvite},
}

// Expand returns scope and everything it implies, including org:read.
func Expand(scope Permission) []Permission {
	out := []Permission{scope}
	for i := 0; i < len(out); i++ {
		out = append(out, implies[out[i]]...)
	}
	if scope != OrgRead {
		out = append(out, OrgRead)
	}
	return out
}

// Covers reports whether a credential with scopes may use perm. Hierarchy-aware: never compare scope strings directly.
func Covers(scopes []Permission, perm Permission) bool {
	for _, s := range scopes {
		if slices.Contains(Expand(s), perm) {
			return true
		}
	}
	return false
}

// HeldBy reports whether every permission implied by scope is in perms (token creation, §6.3 rule 1).
func HeldBy(perms []Permission, scope Permission) bool {
	for _, p := range Expand(scope) {
		if p != ConfigWrite && !slices.Contains(perms, p) {
			return false
		}
	}
	return true
}

// ParseScopes validates new-vocabulary scope strings (permissions or the config:write bundle) and removes duplicates.
func ParseScopes(in []string) ([]Permission, error) {
	out := make([]Permission, 0, len(in))
	for _, s := range in {
		p := Permission(strings.TrimSpace(s))
		if _, ok := lookup(p); !ok && p != ConfigWrite {
			return nil, fmt.Errorf("unknown scope %q", s)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// MapLegacyScopes maps scaffold scopes to the new vocabulary (§3.3 legacy mapping): read:stats → stats:read,
// write:config → config:write, ingest → ingest:write, read:visits → visits:read, admin → every Admin permission.
// Unknown scopes are dropped, so the result is never wider than the input.
func MapLegacyScopes(legacy []string) []Permission {
	var out []Permission
	add := func(ps ...Permission) {
		for _, p := range ps {
			if !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	for _, s := range legacy {
		switch s {
		case "read:stats":
			add(StatsRead)
		case "write:config":
			add(ConfigWrite)
		case "ingest":
			add(IngestWrite)
		case "read:visits":
			add(VisitsRead)
		case "admin":
			add(RoleAdmin.Permissions(true)...)
		}
	}
	return out
}

// Holds reports whether the membership's org role grants perm (with its visitor data add-on; site grants not included).
func (m Membership) Holds(perm Permission) bool {
	r, ok := lookup(perm)
	if !ok {
		return false
	}
	granted, _ := r.cellAt(m.Role.col(), m.VisitorData)
	return granted
}

// Held returns what g allows in org: the org role's permissions plus those of every site grant there; nil without a
// membership in org. Token creation and OAuth consent check requested scopes against it (HeldBy).
func Held(g Grants, org uint32) []Permission {
	m, ok := g.Orgs[org]
	if !ok {
		return nil
	}
	perms := m.Role.Permissions(m.VisitorData)
	for _, sg := range g.Sites {
		if sg.OrgID == org {
			perms = append(perms, sg.Role.Permissions(sg.VisitorData)...)
		}
	}
	return perms
}
