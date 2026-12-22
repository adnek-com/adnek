package authz

import (
	"context"
	"slices"
	"sync/atomic"
	"time"
)

// Kind is the type of actor behind a principal.
type Kind uint8

// Principal kinds.
const (
	KindUser Kind = iota + 1
	KindServiceAccount
	KindStaff  // SaaS support staff; not implemented, always denied
	KindSystem // CLI and background jobs: no role checks (the operator has DB access), invariants still apply
)

// CredType is the credential that authenticated the request.
type CredType string

// Credential types (§4.2).
const (
	CredSession       CredType = "session"
	CredPersonalToken CredType = "personal_token"
	CredServiceToken  CredType = "service_token"
	CredOAuth         CredType = "oauth"
	CredAssistant     CredType = "assistant"
	CredStdio         CredType = "stdio"
	CredLegacyToken   CredType = "legacy_token"
	// CredEmbed is an embed token (adke_, MCP concept §5): one subject of an embed profile on /mcp/embed, acting with
	// the rights of the service token that minted it, narrowed to the profile (Restrictions.RowFilter).
	CredEmbed CredType = "embed"
)

// Credential describes how the principal authenticated.
type Credential struct {
	Type CredType
	// TokenType is the type of the token behind Type stdio (personal, service or legacy token): what the token's MCP
	// approvals, client_refs, confirmations and subscriptions are keyed by, so stdio and HTTP share them; the audit
	// names Type. Empty otherwise.
	TokenType CredType
	ID        int64
	Scopes    []Permission // nil for sessions (role permissions only)
	SiteIDs   []uint32     // nil = all sites the owner can access
	ClientID  string       // OAuth client
	Resource  string       // canonical audience of OAuth tokens
	// Restrictions narrow the credential over MCP (tokens and OAuth grants; restrictions.go).
	Restrictions Restrictions
	// WriteWithoutConfirmation: the service account skips T1 confirmations over MCP (never T2 approvals; set by an
	// owner, service_accounts.write_without_confirmation).
	WriteWithoutConfirmation bool
}

// Membership is an org role (of a user or service account) plus the visitor data add-on.
type Membership struct {
	Role        OrgRole
	VisitorData bool
}

// SiteGrant adds a site role on one site of OrgID.
type SiteGrant struct {
	OrgID       uint32
	Role        SiteRole
	VisitorData bool
}

// Grants are loaded with the credential: org roles by org id and site grants by site id.
type Grants struct {
	Orgs  map[uint32]Membership
	Sites map[uint32]SiteGrant
}

// OrgPolicy holds the org policy fields Decide and iam evaluate. Zero values of the P2/P3 switches mean "off".
type OrgPolicy struct {
	MFARequired            bool
	SessionIdleMinutes     int // 0 = no org-specific idle timeout
	SessionMaxHours        int // 0 = no org-specific absolute timeout
	TokenMaxDays           int
	AllowNonExpiringTokens bool
	// MCPEnabled and MCPScopeCeiling apply to everything that runs over MCP (Principal.Via == ViaMCP), whatever the
	// credential, and to OAuth grants: MCP off, or a permission the ceiling does not cover (Covers), is
	// Forbidden(policy). Visitor data over MCP = visits:read in the ceiling; a write = its permission or config:write.
	MCPEnabled      bool
	MCPScopeCeiling []Permission
	// MCPDenyClasses are data classes (MCPDenyClasses) no MCP client of the org may read, whatever its credential.
	MCPDenyClasses []string
	AIEnabled      bool // P3

	// SSO enforcement for the principal's user, filled per user by the grant loader: the org
	// requires SSO, the user's email domain is verified by the org and the user is not an owner (owners are the
	// break-glass accounts). SSOLastLogin is the user's last SSO sign-in to the org (zero = never).
	SSORequired        bool
	SSOTokenReauthDays int
	SSOLastLogin       time.Time
}

// Via is the surface a request came through; the zero value is the REST API and the web UI.
type Via string

// ViaMCP is the MCP server (/mcp over HTTP and adnek mcp --stdio): the org's MCP policy applies on top of the
// credential (Decide step 5), for every credential type.
const ViaMCP Via = "mcp"

// Principal is the authenticated caller (§4.2).
type Principal struct {
	Kind             Kind
	Via              Via
	UserID           int64
	ServiceAccountID int64
	StaffPrincipal   string
	OrgID            uint32 // org-bound credentials; 0 for browser sessions (the org comes from the resource)
	Cred             Credential
	AuthMethod       string    // password | passkey | sso | token
	AAL              uint8     // 1 = one factor, 2 = MFA (a passkey counts as 2; for PATs: the user has a second factor)
	AuthTime         time.Time // last primary authentication, for step-up
	Grants           Grants
	Policies         map[uint32]OrgPolicy
	OrgActivity      map[uint32]time.Time // sessions: last activity per org, for the org idle timeout (§5.5)
	RequestID        string
	InstanceAdmin    bool   // users.is_instance_admin; loaded for browser sessions only (DecideInstance)
	SSOOrgID         uint32 // sessions: the org whose SSO connection this session signed in with (0 = not SSO)
	// MFAOrgID: the AAL 2 of an SSO session came from that org's connection (IdP evidence or its owner's trust
	// setting) and counts only for that org (0 = everywhere).
	MFAOrgID uint32
	// Agent is set while an approved MCP change runs (MCP concept §6.7 T2): the principal is the approving person and
	// Agent the credential that asked for the change; Decide allows only what both allow, with the same flags (so a
	// session-only or sensitive operation never runs for an MCP credential).
	Agent *Principal
	// AgentAccount is set when the principal itself is a service account of kind agent (MCP concept §5), filled by
	// iam.VerifyToken from the token lookup, so neither the REST refusal (agents are MCP-only) nor the MCP audit
	// needs another query.
	AgentAccount *AgentAccount
}

// AgentAccount describes an agent principal (Principal.AgentAccount).
type AgentAccount struct {
	Group            string // agent group label, e.g. "paperclip"; empty for none
	SupervisorUserID int64  // the member who answers for the agent (checked by VerifyToken: it is supervised)
}

// AALFor is the principal's assurance level for a resource of orgID: an SSO-asserted AAL 2 counts only in the org
// whose connection asserted it (SEC-02).
func (p Principal) AALFor(orgID uint32) uint8 {
	if p.MFAOrgID != 0 && p.MFAOrgID != orgID && p.AAL >= 2 {
		return 1
	}
	return p.AAL
}

// Resource is what a permission is checked against. The org always comes from the site or object, never
// from the request. SiteID 0 means an org-level resource.
type Resource struct {
	OrgID             uint32
	SiteID            uint32
	VisitorLogEnabled bool // sites.visitor_log_enabled; required for visits:read
}

// Org returns an org-level resource.
func Org(id uint32) Resource { return Resource{OrgID: id} }

// Site returns a site resource of org orgID.
func Site(orgID, siteID uint32, visitorLogEnabled bool) Resource {
	return Resource{OrgID: orgID, SiteID: siteID, VisitorLogEnabled: visitorLogEnabled}
}

// Flag marks properties of the operation (not of the permission).
type Flag uint8

// Operation flags.
const (
	// SessionOnly: tokens and OAuth clients get Forbidden(session_required) even with a matching scope (§3.4 step 0).
	SessionOnly Flag = 1 << iota
	// Sensitive: session only, and the session's last authentication must be at most StepUpMaxAge old.
	Sensitive
)

// StepUpMaxAge is how old auth_time may be for a sensitive operation (§5.5).
const StepUpMaxAge = 10 * time.Minute

// intrinsic flags of permissions that are always sensitive (§3.4).
var intrinsic = map[Permission]Flag{SecurityManage: Sensitive, OrgDelete: Sensitive}

// Outcome of a decision.
type Outcome uint8

// Outcomes, mapped to HTTP by the callers (§6.6).
const (
	Allow             Outcome = iota
	NotFound                  // 404: the principal cannot see the resource at all
	Forbidden                 // 403 with Reason
	InsufficientScope         // 403 insufficient_scope with Scopes
	ReauthRequired            // 401 reauth_required with Method
)

// Reasons for Forbidden and ReauthRequired, used as problem types.
const (
	ReasonSessionRequired = "session_required"
	ReasonRole            = "forbidden"
	ReasonVisitorData     = "visitor_data"
	ReasonPolicy          = "policy_denied"
	ReasonMFARequired     = "mfa_required"
	ReasonReauth          = "reauth_required"
	ReasonSSORequired     = "sso_required"
	// ReasonSiteRestricted: a credential restricted to some sites (site_ids) asked for an org-level write.
	ReasonSiteRestricted = "site_restricted"
)

// Decision is the result of Decide.
type Decision struct {
	Outcome Outcome
	Reason  string
	Perm    Permission   // the permission that was checked
	Scopes  []Permission // InsufficientScope: the minimal scopes to request
	Method  string       // ReauthRequired: "any", or "sso" (sign in through the org's SSO connection)
}

// Allowed reports whether the decision allows the operation.
func (d Decision) Allowed() bool { return d.Outcome == Allow }

// Decide evaluates perm on r for p (§3.4). It is evaluated on every request; there is no grant cache.
func Decide(p Principal, perm Permission, r Resource, flags ...Flag) Decision {
	f := intrinsic[perm]
	for _, fl := range flags {
		f |= fl
	}
	d := Decision{Perm: perm}
	deny := func(o Outcome, reason string) Decision { d.Outcome, d.Reason = o, reason; return d }
	if p.Agent != nil { // an approved change: the requester's rights too (never nested)
		a := *p.Agent
		a.Agent = nil
		if ad := Decide(a, perm, r, flags...); !ad.Allowed() {
			return ad
		}
	}

	// 0. session-only operations, before any scope check.
	if f&(SessionOnly|Sensitive) != 0 && p.Cred.Type != CredSession && p.Kind != KindSystem {
		return deny(Forbidden, ReasonSessionRequired)
	}
	if p.Kind == KindSystem {
		return d
	}
	row, known := lookup(perm)
	// 1. org binding and visibility. Staff (SaaS) is not implemented: fail closed.
	if !known || r.OrgID == 0 || (p.Kind != KindUser && p.Kind != KindServiceAccount) {
		return deny(NotFound, "")
	}
	if p.OrgID != 0 && p.OrgID != r.OrgID {
		return deny(NotFound, "")
	}
	m, member := p.Grants.Orgs[r.OrgID]
	if !member {
		return deny(NotFound, "")
	}
	// A site outside the credential's site_ids is invisible (§6.6), whatever the role says.
	if r.SiteID != 0 && p.Cred.SiteIDs != nil && !slices.Contains(p.Cred.SiteIDs, r.SiteID) {
		return deny(NotFound, "")
	}
	// ... and it changes nothing org-wide (members, invitations, org settings, all-sites objects), which would reach
	// the sites outside its list.
	if r.SiteID == 0 && p.Cred.SiteIDs != nil && Writes(perm) {
		return deny(Forbidden, ReasonSiteRestricted)
	}

	// 2./3. role permissions: org role ∪ site grant; visitor data add-on and site switch.
	granted, needsVD := holds(p, m, row, r)
	if !granted {
		if canRead, _ := holds(p, m, mustLookup(SitesRead), r); r.SiteID != 0 && !canRead {
			return deny(NotFound, "")
		}
		if needsVD {
			return deny(Forbidden, ReasonVisitorData)
		}
		return deny(Forbidden, ReasonRole)
	}
	if perm == VisitsRead && !r.VisitorLogEnabled {
		return deny(Forbidden, ReasonVisitorData)
	}

	// 5a. MCP policy (everything over MCP, stdio included, and OAuth grants): mcp_enabled and the MCP scope ceiling.
	// Checked before the scopes, so what the org does not allow over MCP is not offered for a step-up either.
	pol := p.Policies[r.OrgID]
	if (p.Via == ViaMCP || p.Cred.Type == CredOAuth) && (!pol.MCPEnabled || !Covers(pol.MCPScopeCeiling, perm)) {
		return deny(Forbidden, ReasonPolicy)
	}

	// 4. credential scopes ∩ role. IAM, billing, ingest etc. are never available to OAuth clients; a few more are over
	// MCP (OAuthGrantableMCP: /mcp tokens are only accepted on /mcp, which sets Via).
	if p.Cred.Type == CredOAuth && !OAuthGrantable(perm) && !(p.Via == ViaMCP && OAuthGrantableMCP(perm)) {
		return deny(Forbidden, ReasonPolicy)
	}
	if p.Cred.Scopes != nil && !Covers(p.Cred.Scopes, perm) {
		d.Scopes = []Permission{perm}
		return deny(InsufficientScope, "")
	}

	// 5b. other org policies.
	if p.Cred.Type == CredAssistant && !pol.AIEnabled {
		return deny(Forbidden, ReasonPolicy)
	}

	// 6. MFA (also for PATs), SSO enforcement, org session timeouts, step-up.
	if pol.MFARequired && p.Kind == KindUser && p.AALFor(r.OrgID) < 2 {
		return deny(Forbidden, ReasonMFARequired)
	}
	now := time.Now()
	// SSO required (§5.7): a session must come from this org's connection; tokens and OAuth grants of the user work
	// only while the last SSO sign-in to the org is recent (IdP offboarding reaches tokens without SCIM).
	if pol.SSORequired && p.Kind == KindUser {
		if p.Cred.Type == CredSession && p.SSOOrgID != r.OrgID {
			d.Method = "sso"
			return deny(ReauthRequired, ReasonSSORequired)
		}
		days := max(pol.SSOTokenReauthDays, 1)
		if p.Cred.Type != CredSession && p.Cred.Type != "" && now.Sub(pol.SSOLastLogin) > time.Duration(days)*24*time.Hour {
			return deny(Forbidden, ReasonSSORequired)
		}
	}
	if p.Cred.Type == CredSession {
		if pol.SessionMaxHours > 0 && now.Sub(p.AuthTime) > time.Duration(pol.SessionMaxHours)*time.Hour {
			d.Method = "any"
			return deny(ReauthRequired, ReasonReauth)
		}
		if last, ok := p.OrgActivity[r.OrgID]; ok && pol.SessionIdleMinutes > 0 &&
			now.Sub(last) > time.Duration(pol.SessionIdleMinutes)*time.Minute {
			d.Method = "any"
			return deny(ReauthRequired, ReasonReauth)
		}
	}
	if f&Sensitive != 0 && now.Sub(p.AuthTime) > StepUpMaxAge {
		d.Method = "any"
		return deny(ReauthRequired, ReasonReauth)
	}
	// 7. Allow. Auditing is the caller's job (§4.8).
	return d
}

// DecideAccount checks operations on the principal's own account (/me), which need no permission:
// mutating ones are session only, credential changes are sensitive (§3.4).
func DecideAccount(p Principal, flags ...Flag) Decision {
	var f Flag
	for _, fl := range flags {
		f |= fl
	}
	if p.Kind != KindUser {
		return Decision{Outcome: Forbidden, Reason: ReasonRole}
	}
	if f&(SessionOnly|Sensitive) != 0 && p.Cred.Type != CredSession {
		return Decision{Outcome: Forbidden, Reason: ReasonSessionRequired}
	}
	if f&Sensitive != 0 && time.Since(p.AuthTime) > StepUpMaxAge {
		return Decision{Outcome: ReauthRequired, Reason: ReasonReauth, Method: "any"}
	}
	return Decision{}
}

// DecideInstance checks the instance-admin surface (/api/v1/instance/*): a browser session of a
// user with users.is_instance_admin. Everyone else, tokens and OAuth clients of instance admins included, gets
// NotFound, so the surface stays invisible and no org role (not even Owner) reaches it.
func DecideInstance(p Principal) Decision {
	if p.Kind != KindUser || !p.InstanceAdmin || p.Cred.Type != CredSession {
		return Decision{Outcome: NotFound, Perm: InstanceAdmin}
	}
	return Decision{Perm: InstanceAdmin}
}

// SitesWith filters candidate sites to those where perm is allowed (list endpoints, list_sites).
func SitesWith(p Principal, perm Permission, candidates []Resource) []uint32 {
	var out []uint32
	for _, r := range candidates {
		if Decide(p, perm, r).Allowed() {
			out = append(out, r.SiteID)
		}
	}
	return out
}

// VisitorLevel reports whether p may read visitor-level data (visits:read) on every site of a query: the
// VisitorLevel of its semantic.Scope. No sites means no.
func VisitorLevel(p Principal, sites ...Resource) bool {
	for _, r := range sites {
		if !Decide(p, VisitsRead, r).Allowed() {
			return false
		}
	}
	return len(sites) > 0
}

// holds evaluates the role part: the org role, plus the site grant on r's site for site-level permissions.
func holds(p Principal, m Membership, row row, r Resource) (granted, needsVD bool) {
	granted, needsVD = row.cellAt(m.Role.col(), m.VisitorData)
	if granted || row.level != LevelSite || r.SiteID == 0 {
		return granted, needsVD
	}
	if g, ok := p.Grants.Sites[r.SiteID]; ok && g.OrgID == r.OrgID {
		sg, sNeeds := row.cellAt(g.Role.col(), g.VisitorData)
		return sg, needsVD || sNeeds
	}
	return false, needsVD
}

func mustLookup(p Permission) row {
	r, _ := lookup(p)
	return r
}

type ctxKey struct{}

// WithPrincipal returns a context carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

type tenantKey struct{}

// AllOrgs is the tenant of system work (background jobs, admin commands): row-level security lets it read and
// write every org. Org ids are Postgres integers, so it never collides with a real org.
const AllOrgs = ^uint32(0)

// tenantSlot is a request's tenant, set by Scope once an authorization decided on an org.
type tenantSlot struct{ org atomic.Uint32 }

// WithTenant scopes the Postgres row-level security of everything done with ctx to org: rows of
// other orgs in the protected tables are invisible and cannot be written. It only narrows what a query sees; the
// permission check stays authz.Decide's job. 0 = no org: tenant tables look empty (fail-closed).
func WithTenant(ctx context.Context, org uint32) context.Context {
	return context.WithValue(ctx, tenantKey{}, org)
}

// System scopes ctx to every org (AllOrgs): background jobs and admin commands only, never a request.
func System(ctx context.Context) context.Context { return WithTenant(ctx, AllOrgs) }

// WithRequestTenant gives a request a tenant that starts empty (tenant tables look empty) and is set by Scope once
// the request is authorized on an org. Every goroutine of the request shares it.
func WithRequestTenant(ctx context.Context) context.Context {
	return context.WithValue(ctx, tenantKey{}, &tenantSlot{})
}

// Scope sets the tenant of a request context (WithRequestTenant) to org, which an authorization just allowed. A
// later decision on another org moves it (a request that spans orgs sees one at a time). No-op on other contexts.
func Scope(ctx context.Context, org uint32) {
	if s, ok := ctx.Value(tenantKey{}).(*tenantSlot); ok && org != 0 && org != AllOrgs {
		s.org.Store(org)
	}
}

// Tenant returns the org that row-level security is scoped to for ctx: WithTenant's, else the org of an
// org-bound principal (tokens, OAuth grants), else the request's (Scope). 0 = none (tenant tables look empty);
// AllOrgs = system work.
func Tenant(ctx context.Context) uint32 {
	v := ctx.Value(tenantKey{})
	if org, ok := v.(uint32); ok {
		return org
	}
	if p, ok := FromContext(ctx); ok && p.OrgID != 0 {
		return p.OrgID
	}
	if s, ok := v.(*tenantSlot); ok {
		return s.org.Load()
	}
	return 0
}

// FromContext returns the principal stored by WithPrincipal.
func FromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}
