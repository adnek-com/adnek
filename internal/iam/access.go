package iam

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

// Permission checks (members:manage, service_accounts:manage, session only, step-up) are the caller's job via
// authz.Decide; the Service enforces the invariants of §2.2 and §6.3 for every caller, including the CLI
// (an authz.KindSystem principal skips only the actor's role comparison).

// validMembership rejects unknown roles and the visitor data add-on where it cannot apply (§3.1).
func validMembership(m authz.Membership) error {
	if !m.Role.Valid() {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidInput, m.Role)
	}
	if m.VisitorData && (m.Role == authz.RoleMember || m.Role == authz.RoleBilling) {
		return fmt.Errorf("%w: role %s cannot have visitor data", ErrInvalidInput, m.Role)
	}
	return nil
}

// canAssign reports whether actor may hand out role in org (roles up to their own, §3.2).
func canAssign(actor authz.Principal, orgID uint32, role authz.OrgRole) bool {
	if actor.Kind == authz.KindSystem {
		return true
	}
	m, ok := actor.Grants.Orgs[orgID]
	return ok && authz.CanAssign(m.Role, role)
}

// AddMember adds a user to an org (setup, CLI, break-glass). Invitations use AcceptInvitation.
func (s *Service) AddMember(ctx context.Context, actor authz.Principal, orgID uint32, userID int64, m authz.Membership) error {
	if err := validMembership(m); err != nil {
		return err
	}
	if !canAssign(actor, orgID, m.Role) {
		return ErrForbidden
	}
	return s.store.AddMembership(ctx, orgID, userID, m, actor.UserID)
}

// NewInvitation is the input of Invite. Delivery "link" (no SMTP) does not verify the address (§5.4).
type NewInvitation struct {
	OrgID       uint32
	Email       string
	Role        authz.OrgRole
	VisitorData bool
	SiteGrants  []InvitedSiteGrant
	Delivery    string        // email | link
	TTL         time.Duration // 0 = 7 days; max 30 days
}

// Invite creates an invitation and returns its token (sent by email or shown to the inviter once).
func (s *Service) Invite(ctx context.Context, inviter authz.Principal, in NewInvitation) (string, Invitation, error) {
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return "", Invitation{}, err
	}
	if err := validMembership(authz.Membership{Role: in.Role, VisitorData: in.VisitorData}); err != nil {
		return "", Invitation{}, err
	}
	for _, g := range in.SiteGrants {
		if !g.Role.Valid() || g.SiteID == 0 {
			return "", Invitation{}, fmt.Errorf("%w: invalid site grant", ErrInvalidInput)
		}
	}
	if in.Delivery != "email" && in.Delivery != "link" {
		return "", Invitation{}, fmt.Errorf("%w: delivery must be email or link", ErrInvalidInput)
	}
	if in.TTL == 0 {
		in.TTL = InvitationTTL
	}
	if in.TTL < 0 || in.TTL > InvitationMaxTTL {
		return "", Invitation{}, fmt.Errorf("%w: invitations expire within 30 days", ErrInvalidInput)
	}
	if inviter.Kind != authz.KindUser || !canAssign(inviter, in.OrgID, in.Role) {
		return "", Invitation{}, ErrForbidden
	}
	tok := randomToken()
	inv, err := s.store.CreateInvitation(ctx, Invitation{
		OrgID: in.OrgID, Email: email, Role: in.Role, VisitorData: in.VisitorData, SiteGrants: in.SiteGrants,
		Delivery: in.Delivery, TokenHash: sha(tok), InvitedBy: inviter.UserID, ExpiresAt: s.now().Add(in.TTL),
	})
	return tok, inv, err
}

// Invitation returns an open invitation by token (preview before accepting).
func (s *Service) Invitation(ctx context.Context, token string) (Invitation, error) {
	inv, err := s.store.InvitationByHash(ctx, sha(token))
	if errors.Is(err, ErrNotFound) {
		return Invitation{}, ErrInvitationInvalid
	}
	if err != nil {
		return Invitation{}, err
	}
	if inv.AcceptedAt != nil || inv.RevokedAt != nil || !s.now().Before(inv.ExpiresAt) {
		return Invitation{}, ErrInvitationInvalid
	}
	return inv, nil
}

// AcceptInvitation makes userID a member (§5.4, §2.2):
//   - the invitation's address must be the user's;
//   - the inviter must still hold members:manage and a role ≥ the invited role, else the invitation is void;
//   - an emailed invitation verifies the address; a copied link does not, and an unverified user who already
//     belongs to an org cannot accept another one (ErrEmailNotVerified) until the address is verified.
func (s *Service) AcceptInvitation(ctx context.Context, token string, userID int64) error {
	inv, err := s.Invitation(ctx, token)
	if err != nil {
		return err
	}
	ctx = authz.WithTenant(ctx, inv.OrgID) // row-level security: the invitation's org, found by its token
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Email != inv.Email || u.Status != "active" {
		return ErrForbidden
	}
	if inv.InvitedBy == 0 {
		return ErrInvitationInvalid
	}
	// The inviter must still be allowed to grant the role: an active account (disabling them voids their open
	// invitations until they are enabled again) holding members:manage and a role that covers it.
	if inviter, err := s.store.UserByID(ctx, inv.InvitedBy); errors.Is(err, ErrNotFound) || err == nil && inviter.Status != "active" {
		return ErrInvitationInvalid
	} else if err != nil {
		return err
	}
	m, err := s.store.Membership(ctx, inv.OrgID, inv.InvitedBy)
	if errors.Is(err, ErrNotFound) {
		return ErrInvitationInvalid
	}
	if err != nil {
		return err
	}
	if !slices.Contains(m.Role.Permissions(m.VisitorData), authz.MembersManage) || !authz.CanAssign(m.Role, inv.Role) {
		return ErrInvitationInvalid
	}
	verify := inv.Delivery == "email"
	if !verify && u.EmailVerifiedAt == nil {
		g, _, err := s.store.UserGrants(ctx, u.ID)
		if err != nil {
			return err
		}
		if len(g.Orgs) > 0 {
			return ErrEmailNotVerified
		}
	}
	return s.store.AcceptInvitation(ctx, inv, u.ID, verify)
}

// RevokeInvitation revokes an open invitation of org.
func (s *Service) RevokeInvitation(ctx context.Context, orgID uint32, id int64) error {
	return s.store.RevokeInvitation(ctx, orgID, id)
}

// ResendInvitation gives an open invitation of org a new token and a fresh expiry (InvitationTTL); the old link
// stops working. The resender becomes the inviter, so they must be allowed to grant the invited role, like when
// inviting (it is re-checked at acceptance). delivery is email or link, as for Invite.
func (s *Service) ResendInvitation(ctx context.Context, p authz.Principal, orgID uint32, id int64, delivery string) (string, Invitation, error) {
	list, err := s.store.ListInvitations(ctx, orgID)
	if err != nil {
		return "", Invitation{}, err
	}
	i := slices.IndexFunc(list, func(inv Invitation) bool { return inv.ID == id })
	if i < 0 {
		return "", Invitation{}, ErrNotFound
	}
	inv := list[i]
	if p.Kind != authz.KindUser || !canAssign(p, orgID, inv.Role) {
		return "", Invitation{}, ErrForbidden
	}
	tok := randomToken()
	inv.TokenHash, inv.ExpiresAt, inv.Delivery, inv.InvitedBy = sha(tok), s.now().Add(InvitationTTL), delivery, p.UserID
	if err := s.store.RenewInvitation(ctx, inv); err != nil {
		return "", Invitation{}, err
	}
	return tok, inv, nil
}

// NewServiceAccount is the input of CreateServiceAccount.
type NewServiceAccount struct {
	OrgID       uint32
	Name        string
	Description string
	Kind        string // integration (default) | agent | ci
	Role        authz.OrgRole
	VisitorData bool
	ExpiresAt   *time.Time
	// Agents only (MCP concept §5): group label, supervisor (required) and the networks its tokens may come from.
	Group            string
	SupervisorUserID int64
	AllowedCIDRs     []netip.Prefix
}

// AgentMaxTTL is the longest an agent's token may live unless it never expires (MCP concept §5, §12.8).
const AgentMaxTTL = 90 * 24 * time.Hour

// agentRoles are the roles an agent may hold: Viewer or Analyst (§8.2), never Admin, Owner or Member (an agent's sites come
// from its token, not from site grants).
var agentRoles = []authz.OrgRole{authz.RoleAnalyst, authz.RoleViewer}

// CreateServiceAccount creates a service account; its role is at most Admin and at most the creator's (§2.2).
// An agent's role is at most Analyst and it needs a supervisor who holds everything the agent's role grants.
func (s *Service) CreateServiceAccount(ctx context.Context, creator authz.Principal, in NewServiceAccount) (ServiceAccount, error) {
	if in.Kind == "" {
		in.Kind = "integration"
	}
	if !slices.Contains([]string{"integration", "agent", "ci"}, in.Kind) {
		return ServiceAccount{}, fmt.Errorf("%w: unknown service account kind %q", ErrInvalidInput, in.Kind)
	}
	if !slices.Contains([]authz.OrgRole{authz.RoleAdmin, authz.RoleAnalyst, authz.RoleViewer, authz.RoleMember}, in.Role) {
		return ServiceAccount{}, fmt.Errorf("%w: service accounts can be admin, analyst, viewer or member", ErrInvalidInput)
	}
	if err := validMembership(authz.Membership{Role: in.Role, VisitorData: in.VisitorData}); err != nil {
		return ServiceAccount{}, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return ServiceAccount{}, fmt.Errorf("%w: name required", ErrInvalidInput)
	}
	in.Group = strings.TrimSpace(in.Group)
	if in.Kind != "agent" && (in.Group != "" || in.SupervisorUserID != 0 || in.AllowedCIDRs != nil) {
		return ServiceAccount{}, fmt.Errorf("%w: group, supervisor and allowed networks are for agents", ErrInvalidInput)
	}
	if in.Kind == "agent" {
		if err := s.checkAgent(ctx, in.OrgID, in.Role, in.VisitorData, in.SupervisorUserID); err != nil {
			return ServiceAccount{}, err
		}
		if len(in.Group) > 50 {
			return ServiceAccount{}, fmt.Errorf("%w: group has at most 50 characters", ErrInvalidInput)
		}
	}
	if !canAssign(creator, in.OrgID, in.Role) {
		return ServiceAccount{}, ErrForbidden
	}
	return s.store.CreateServiceAccount(ctx, ServiceAccount{
		OrgID: in.OrgID, Name: strings.TrimSpace(in.Name), Description: in.Description, Kind: in.Kind,
		Role: in.Role, VisitorData: in.VisitorData, ExpiresAt: in.ExpiresAt, CreatedBy: creator.UserID,
		Group: in.Group, SupervisorUserID: in.SupervisorUserID, AllowedCIDRs: in.AllowedCIDRs,
	})
}

// IngestServiceAccount returns the org's service account for ingest tokens of approved MCP requests (one per org,
// marked as such; concurrent first calls create one): Member, the lowest role, with Site admin on siteID, the lowest
// site role that holds ingest:write. The actor must be able to manage service accounts and hold ingest:write on the
// site. A disabled account is returned as it is: a person disabled it, the caller refuses to add tokens to it.
func (s *Service) IngestServiceAccount(ctx context.Context, actor authz.Principal, orgID, siteID uint32, name, description string) (ServiceAccount, bool, error) {
	if !canAssign(actor, orgID, authz.RoleMember) || !authz.Decide(actor, authz.ServiceAccountsManage, authz.Org(orgID)).Allowed() ||
		!authz.Decide(actor, authz.IngestWrite, authz.Site(orgID, siteID, false)).Allowed() {
		return ServiceAccount{}, false, ErrForbidden
	}
	return s.store.EnsureIngestServiceAccount(ctx, ServiceAccount{OrgID: orgID, Name: name, Description: description,
		Kind: "integration", Role: authz.RoleMember, CreatedBy: actor.UserID}, siteID)
}

// checkAgent enforces an agent's role (at most Analyst) and its supervisor: an active member of org whose own org
// role and visitor data add-on cover everything the agent's role grants, so they can judge what it does.
func (s *Service) checkAgent(ctx context.Context, orgID uint32, role authz.OrgRole, visitorData bool, supervisor int64) error {
	if !slices.Contains(agentRoles, role) {
		return fmt.Errorf("%w: agents can be analyst or viewer", ErrInvalidInput)
	}
	return s.checkSupervisor(ctx, orgID, role, visitorData, supervisor)
}

// checkSupervisor returns ErrInvalidInput (with the reason) unless supervisor answers for an agent of org with role
// and visitorData: set, a member of org, active, and holding everything the agent's role grants.
func (s *Service) checkSupervisor(ctx context.Context, orgID uint32, role authz.OrgRole, visitorData bool, supervisor int64) error {
	if supervisor == 0 {
		return fmt.Errorf("%w: an agent needs a supervisor", ErrInvalidInput)
	}
	m, err := s.store.Membership(ctx, orgID, supervisor)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: the supervisor must be a member of the organization", ErrInvalidInput)
	}
	if err != nil {
		return err
	}
	u, err := s.store.UserByID(ctx, supervisor)
	if err != nil {
		return err
	}
	return supervisorGap(m, u.Status == "active", role, visitorData)
}

// supervisorGap is checkSupervisor for a member with membership m whose account is active or not.
func supervisorGap(m authz.Membership, active bool, role authz.OrgRole, visitorData bool) error {
	if !active {
		return fmt.Errorf("%w: the supervisor's account is disabled", ErrInvalidInput)
	}
	held := m.Role.Permissions(m.VisitorData)
	for _, p := range role.Permissions(visitorData) {
		if !authz.HeldBy(held, p) {
			return fmt.Errorf("%w: the supervisor lacks %s, which the agent would get", ErrInvalidInput, p)
		}
	}
	return nil
}

// UnsupervisedAgents lists org's agents that no supervisor answers for: none assigned (or the user was deleted),
// removed from the org, disabled, or no longer holding the agent's role. They are suspended: VerifyToken refuses
// their tokens (ErrAgentUnsupervised) until an owner or admin assigns a supervisor (UpdateServiceAccount), or the
// supervisor is enabled or given the role again. Nothing is stored: the state follows the supervisor's membership.
func (s *Service) UnsupervisedAgents(ctx context.Context, orgID uint32) ([]ServiceAccount, error) {
	sas, err := s.store.ListServiceAccounts(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var members []Member
	var out []ServiceAccount
	for _, sa := range sas {
		if sa.Kind != "agent" {
			continue
		}
		if members == nil {
			if members, err = s.store.ListMembers(ctx, orgID); err != nil {
				return nil, err
			}
		}
		i := slices.IndexFunc(members, func(m Member) bool { return m.User.ID == sa.SupervisorUserID })
		if sa.SupervisorUserID == 0 || i < 0 || supervisorGap(authz.Membership{Role: members[i].Role, VisitorData: members[i].VisitorData},
			members[i].User.Status == "active", sa.Role, sa.VisitorData) != nil {
			out = append(out, sa)
		}
	}
	return out, nil
}

// AgentChange is an agent that a change of a member suspended (no supervisor answers for it any more) or resumed.
type AgentChange struct {
	OrgID     uint32
	Agent     ServiceAccount
	Suspended bool // false: resumed
}

// AgentChanges lists, once a change has happened, the agents it suspended or resumed, by org and agent id (WatchAgents).
type AgentChanges func(ctx context.Context) ([]AgentChange, error)

// WatchAgents notes the suspended, enabled agents (UnsupervisedAgents) of every org userID belongs to, before a change
// of that member that can suspend or resume the agents they supervise: a new role, removal, disabling or enabling the
// account (which counts in all their orgs), an SSO group mapping. The returned func then lists what the change did,
// per org, so each suspension and resumption is audited once, in its own org.
func (s *Service) WatchAgents(ctx context.Context, userID int64) (AgentChanges, error) {
	g, _, err := s.store.UserGrants(ctx, userID)
	if err != nil {
		return nil, err
	}
	before := make(map[uint32]map[int64]ServiceAccount, len(g.Orgs))
	for org := range g.Orgs {
		if before[org], err = s.suspendedAgents(ctx, org); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) ([]AgentChange, error) {
		var out []AgentChange
		for _, org := range slices.Sorted(maps.Keys(before)) {
			after, err := s.suspendedAgents(ctx, org)
			if err != nil {
				return nil, err
			}
			for _, id := range slices.Sorted(maps.Keys(after)) {
				if _, was := before[org][id]; !was {
					out = append(out, AgentChange{OrgID: org, Agent: after[id], Suspended: true})
				}
			}
			for _, id := range slices.Sorted(maps.Keys(before[org])) {
				if _, is := after[id]; !is {
					out = append(out, AgentChange{OrgID: org, Agent: before[org][id]})
				}
			}
		}
		return out, nil
	}, nil
}

// suspendedAgents returns org's enabled agents without a supervisor by id (a disabled agent is off anyway).
func (s *Service) suspendedAgents(ctx context.Context, org uint32) (map[int64]ServiceAccount, error) {
	list, err := s.UnsupervisedAgents(authz.WithTenant(ctx, org), org)
	if err != nil {
		return nil, err
	}
	out := map[int64]ServiceAccount{}
	for _, sa := range list {
		if sa.DisabledAt == nil {
			out[sa.ID] = sa
		}
	}
	return out, nil
}

// TokenRequest is the input of CreatePersonalToken and CreateServiceToken.
type TokenRequest struct {
	OrgID        uint32
	Name         string
	Scopes       []authz.Permission
	SiteIDs      []uint32           // nil = all sites the owner can access
	TTL          time.Duration      // 0 = 90 days; max org policy token_max_days
	NeverExpires bool               // service tokens if the org allows them; agent tokens if an owner or admin creates them
	Restrictions authz.Restrictions // MCP restrictions; validated by tokenSpec
	// OAuthClient makes an agent's token an OAuth client (client.go) instead of a bearer token: private_key_jwt with the
	// public keys ClientJWKS, or a client secret when ClientJWKS is nil.
	OAuthClient bool
	ClientJWKS  []byte
}

// heldPermissions is what grants allow in org: org role ∪ site grants of that org.
func heldPermissions(g authz.Grants, orgID uint32) []authz.Permission {
	m, ok := g.Orgs[orgID]
	if !ok {
		return nil
	}
	perms := m.Role.Permissions(m.VisitorData)
	for _, sg := range g.Sites {
		if sg.OrgID == orgID {
			perms = append(perms, sg.Role.Permissions(sg.VisitorData)...)
		}
	}
	return perms
}

// tokenKind says what a token is for (tokenSpec): a personal token, a service token, or an agent's service token.
type tokenKind uint8

const (
	personalToken tokenKind = iota
	serviceToken
	agentToken
)

// tokenSpec validates scopes ⊆ perms and computes the expiry (§6.3). A service token may never expire if the org
// policy allows it. An agent is MCP-only, so its token's scopes must be covered by authz.MCPCeilingAreas; it lives at
// most AgentMaxTTL unless it never expires, which an owner or admin (ownerOrAdmin) chooses per agent, whatever the
// org policy (MCP concept §12.8).
func (s *Service) tokenSpec(ctx context.Context, in *TokenRequest, perms []authz.Permission, kind tokenKind, ownerOrAdmin bool) (*time.Time, error) {
	if strings.TrimSpace(in.Name) == "" || len(in.Scopes) == 0 {
		return nil, fmt.Errorf("%w: name and at least one scope required", ErrInvalidInput)
	}
	if err := in.Restrictions.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	if in.SiteIDs != nil && len(in.SiteIDs) == 0 { // stored as NULL, which means all sites: the opposite of the intent
		return nil, fmt.Errorf("%w: site_ids must list at least one site; omit it for all sites", ErrInvalidInput)
	}
	for _, sc := range in.Scopes {
		if _, err := authz.ParseScopes([]string{string(sc)}); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
		}
		if kind == agentToken && !authz.Covers(authz.MCPCeilingAreas, sc) {
			return nil, fmt.Errorf("%w: agents use MCP only; scope %s is not available to them", ErrInvalidInput, sc)
		}
		if kind == personalToken && sc == authz.EmbedMint { // an app's backend mints, never a person (embed.go)
			return nil, fmt.Errorf("%w: %s is for service tokens only", ErrInvalidInput, sc)
		}
		if !authz.HeldBy(perms, sc) {
			return nil, fmt.Errorf("%w: scope %s exceeds the owner's permissions", ErrForbidden, sc)
		}
	}
	pol, err := s.store.OrgPolicy(ctx, in.OrgID)
	if err != nil {
		return nil, err
	}
	if in.NeverExpires {
		allowed := kind == serviceToken && pol.AllowNonExpiringTokens
		if kind == agentToken {
			allowed = ownerOrAdmin
		}
		if !allowed {
			return nil, fmt.Errorf("%w: non-expiring tokens are not allowed", ErrInvalidInput)
		}
		return nil, nil
	}
	if in.TTL == 0 {
		in.TTL = TokenDefaultTTL
	}
	maxDays := max(pol.TokenMaxDays, 1)
	if kind == agentToken {
		maxDays = min(maxDays, int(AgentMaxTTL/(24*time.Hour)))
	}
	if in.TTL < 0 || in.TTL > time.Duration(maxDays)*24*time.Hour {
		return nil, fmt.Errorf("%w: tokens expire within %d days in this organisation", ErrInvalidInput, maxDays)
	}
	exp := s.now().Add(in.TTL)
	return &exp, nil
}

// CreatePersonalToken creates a PAT for the creator in in.OrgID and returns the plaintext once.
// Scopes must be held by the creator now; on every use they are intersected with the creator's role again.
func (s *Service) CreatePersonalToken(ctx context.Context, creator authz.Principal, in TokenRequest) (string, Token, error) {
	if creator.Kind != authz.KindUser {
		return "", Token{}, ErrForbidden
	}
	perms := heldPermissions(creator.Grants, in.OrgID)
	if perms == nil {
		return "", Token{}, ErrForbidden
	}
	exp, err := s.tokenSpec(ctx, &in, perms, personalToken, false)
	if err != nil {
		return "", Token{}, err
	}
	// IAM-5: a personal token counts as two-step verification only through the owner's own passkey or authenticator
	// app (IdP-asserted MFA is not the token's); in an org that requires it, a token without one would be refused on
	// every call.
	if pol, err := s.store.OrgPolicy(ctx, in.OrgID); err != nil {
		return "", Token{}, err
	} else if pol.MFARequired {
		if u, err := s.store.UserByID(ctx, creator.UserID); err != nil {
			return "", Token{}, err
		} else if !u.HasSecondFactor() {
			return "", Token{}, fmt.Errorf("%w: this organisation requires two-step verification; personal tokens need a passkey or authenticator app on your account", ErrInvalidInput)
		}
	}
	return s.createToken(ctx, PrefixPersonal, Token{
		OrgID: in.OrgID, Name: strings.TrimSpace(in.Name), Kind: TokenKindPersonal, UserID: creator.UserID,
		Scopes: in.Scopes, SiteIDs: in.SiteIDs, CreatedBy: creator.UserID, ExpiresAt: exp, Restrictions: in.Restrictions,
	})
}

// CreateServiceToken creates a token for service account saID; the creator's role must be ≥ the account's.
func (s *Service) CreateServiceToken(ctx context.Context, creator authz.Principal, saID int64, in TokenRequest) (string, Token, error) {
	sa, err := s.store.ServiceAccountByID(ctx, in.OrgID, saID)
	if err != nil {
		return "", Token{}, err
	}
	if sa.DisabledAt != nil || sa.Kind == "legacy" {
		return "", Token{}, ErrForbidden
	}
	if !canAssign(creator, in.OrgID, sa.Role) {
		return "", Token{}, ErrForbidden
	}
	g, _, err := s.store.ServiceAccountGrants(ctx, sa.ID)
	if err != nil {
		return "", Token{}, err
	}
	kind := serviceToken
	if sa.Kind == "agent" {
		kind = agentToken
	}
	// Only a person signed in as owner or admin chooses "never expires" for an agent (the API: session and step-up).
	r, _ := actorRole(creator, in.OrgID)
	ownerOrAdmin := creator.Kind == authz.KindUser && (r == authz.RoleOwner || r == authz.RoleAdmin)
	if in.OAuthClient && kind != agentToken {
		return "", Token{}, fmt.Errorf("%w: OAuth client credentials are for agents", ErrInvalidInput)
	}
	exp, err := s.tokenSpec(ctx, &in, heldPermissions(g, in.OrgID), kind, ownerOrAdmin)
	if err != nil {
		return "", Token{}, err
	}
	t := Token{
		OrgID: in.OrgID, Name: strings.TrimSpace(in.Name), Kind: TokenKindService, ServiceAccountID: sa.ID,
		Scopes: in.Scopes, SiteIDs: in.SiteIDs, CreatedBy: creator.UserID, ExpiresAt: exp,
		Restrictions: agentDefault(sa, in.Restrictions),
	}
	if in.OAuthClient { // the plaintext is the client secret ("" with keys)
		return s.createAgentClient(ctx, t, in.ClientJWKS)
	}
	return s.createToken(ctx, PrefixService, t)
}

// agentDefault fills in the write mode agents get unless told otherwise (MCP concept §6.3): they propose, people act.
func agentDefault(sa ServiceAccount, r authz.Restrictions) authz.Restrictions {
	if sa.Kind == "agent" && r.WriteMode == "" {
		r.WriteMode = authz.WritePropose
	}
	return r
}

// SetTokenRestrictions replaces the MCP restrictions of token t, which the caller found among the actor's own tokens
// or a service account's. A personal token only by its owner; a service token only by an actor whose role is at least
// the account's (as for creating one). They narrow the token only, so loosening them never exceeds its scopes.
func (s *Service) SetTokenRestrictions(ctx context.Context, actor authz.Principal, t Token, r authz.Restrictions) (Token, error) {
	if err := r.Validate(); err != nil {
		return Token{}, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	switch {
	case t.Kind == TokenKindPersonal:
		if actor.Kind != authz.KindUser || actor.UserID != t.UserID {
			return Token{}, ErrForbidden
		}
	case t.ServiceAccountID != 0:
		sa, err := s.store.ServiceAccountByID(ctx, t.OrgID, t.ServiceAccountID)
		if err != nil {
			return Token{}, err
		}
		if !canAssign(actor, t.OrgID, sa.Role) {
			return Token{}, ErrForbidden
		}
		r = agentDefault(sa, r)
	default: // legacy tokens without an owner
		return Token{}, ErrForbidden
	}
	if err := s.store.SetTokenRestrictions(ctx, t.OrgID, t.ID, r); err != nil {
		return Token{}, err
	}
	t.Restrictions = r
	return t, nil
}

func (s *Service) createToken(ctx context.Context, prefix string, t Token) (string, Token, error) {
	plaintext := NewToken(prefix)
	t.Hash, t.Last4 = HashToken(plaintext), plaintext[len(plaintext)-4:]
	t, err := s.store.CreateToken(ctx, t)
	if err != nil {
		return "", Token{}, err
	}
	return plaintext, t, nil
}

// RevokeToken revokes a token of org (effective on the next request: there is no token cache).
func (s *Service) RevokeToken(ctx context.Context, orgID uint32, id int64) error {
	return s.store.RevokeToken(ctx, orgID, id)
}

// RevokeAgentTokens revokes every token of org's agent service accounts and returns how many.
func (s *Service) RevokeAgentTokens(ctx context.Context, orgID uint32) (int64, error) {
	return s.store.RevokeAgentTokens(ctx, orgID)
}

// VerifyToken resolves a bearer token (adkp_, adks_ or legacy adk_) to a principal. Malformed tokens fail
// without a DB lookup; revoked, expired and orphaned ones (removed member, disabled user or service account)
// return ErrUnauthenticated. Store errors are returned as is (500, never 401).
func (s *Service) VerifyToken(ctx context.Context, plaintext string) (authz.Principal, error) {
	prefix, ok := ParseToken(plaintext)
	if !ok {
		return authz.Principal{}, ErrUnauthenticated
	}
	t, err := s.store.TokenByHash(ctx, HashToken(plaintext))
	if errors.Is(err, ErrNotFound) {
		return authz.Principal{}, ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, err
	}
	if t.OAuthClientID != "" { // an OAuth client authenticates at /oauth/token, never as a bearer token
		return authz.Principal{}, ErrUnauthenticated
	}
	if t.AllowedCIDRs != nil && !inPrefixes(t.AllowedCIDRs, clientIPFrom(ctx)) {
		return authz.Principal{}, ErrNetworkNotAllowed // an agent's token from outside its networks (stdio has no address)
	}
	return s.tokenPrincipal(ctx, t, prefix) // ErrAgentUnsupervised comes with the agent's identity only (no grants)
}

// TokenPrincipal is the current principal of token id of org, as VerifyToken would resolve it (without the network
// check: the token is not presented): an approved MCP change runs with the rights its requester has now (MCP concept
// §6.7). A revoked, expired or orphaned token is ErrUnauthenticated.
func (s *Service) TokenPrincipal(ctx context.Context, orgID uint32, id int64) (authz.Principal, error) {
	t, err := s.store.TokenByID(ctx, orgID, id)
	if errors.Is(err, ErrNotFound) {
		return authz.Principal{}, ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, err
	}
	prefix := PrefixService
	if t.Kind == TokenKindPersonal {
		prefix = PrefixPersonal
	}
	return s.tokenPrincipal(ctx, t, prefix)
}

// SetWriteWithoutConfirmation lets service account saID of org skip MCP confirmations (T1, never T2 approvals), or
// not. Owners only (security:manage, a fresh session: the API checks it).
func (s *Service) SetWriteWithoutConfirmation(ctx context.Context, orgID uint32, saID int64, enabled bool) error {
	return s.store.SetWriteWithoutConfirmation(ctx, orgID, saID, enabled)
}

func (s *Service) tokenPrincipal(ctx context.Context, t Token, prefix string) (authz.Principal, error) {
	var err error
	if t.RevokedAt != nil || (t.ExpiresAt != nil && !s.now().Before(*t.ExpiresAt)) || !t.OwnerActive {
		return authz.Principal{}, ErrUnauthenticated
	}
	ctx = authz.WithTenant(ctx, t.OrgID) // the token acts in its org only (row-level security)
	p := authz.Principal{
		OrgID: t.OrgID, AuthMethod: "token",
		Cred: authz.Credential{ID: t.ID, Scopes: tokenScopes(t), SiteIDs: t.SiteIDs, Restrictions: t.Restrictions,
			WriteWithoutConfirmation: t.WriteWithoutConfirmation && t.ServiceAccountID != 0},
	}
	switch {
	case prefix == PrefixPersonal && t.Kind == TokenKindPersonal && t.UserID != 0:
		p.Kind, p.UserID, p.Cred.Type = authz.KindUser, t.UserID, authz.CredPersonalToken
		p.AAL = 1
		if t.OwnerHasMFA {
			p.AAL = 2
		}
		if p.Grants, p.Policies, err = s.store.UserGrants(ctx, t.UserID); err != nil {
			return authz.Principal{}, err
		}
		if _, member := p.Grants.Orgs[t.OrgID]; !member {
			return authz.Principal{}, ErrUnauthenticated // removed from the org: the token is dead (§12.4)
		}
	case prefix != PrefixPersonal && t.Kind == TokenKindService && t.ServiceAccountID != 0:
		p.Kind, p.ServiceAccountID, p.Cred.Type = authz.KindServiceAccount, t.ServiceAccountID, authz.CredServiceToken
		if prefix == PrefixLegacy {
			p.Cred.Type = authz.CredLegacyToken
		}
		if p.Grants, p.Policies, err = s.store.ServiceAccountGrants(ctx, t.ServiceAccountID); err != nil {
			return authz.Principal{}, err
		}
		if t.Agent { // suspended while no supervisor answers for it (UnsupervisedAgents); the lookup brought their state
			m := p.Grants.Orgs[t.OrgID]
			if t.SupervisorUserID == 0 || t.Supervisor == nil || supervisorGap(*t.Supervisor, t.SupervisorActive, m.Role, m.VisitorData) != nil {
				// Who was refused, for the refusal's audit (MCP): no grants or policies, so it allows nothing.
				return authz.Principal{Kind: p.Kind, ServiceAccountID: p.ServiceAccountID, OrgID: p.OrgID, AuthMethod: p.AuthMethod,
					Cred: authz.Credential{Type: p.Cred.Type, ID: p.Cred.ID}}, ErrAgentUnsupervised
			}
			p.AgentAccount = &authz.AgentAccount{Group: t.AgentGroup, SupervisorUserID: t.SupervisorUserID}
			// Tokens from before 00108 store no write mode; agents propose all the same (§6.3), never direct.
			p.Cred.Restrictions = agentDefault(ServiceAccount{Kind: "agent"}, p.Cred.Restrictions)
		}
	case prefix == PrefixLegacy && t.Kind == TokenKindService && t.ServiceAccountID == 0 && t.UserID == 0:
		// Not migrated yet (before M2): behaves like its future legacy service account (role admin).
		pol, err := s.store.OrgPolicy(ctx, t.OrgID)
		if err != nil {
			return authz.Principal{}, err
		}
		p.Kind, p.Cred.Type = authz.KindServiceAccount, authz.CredLegacyToken
		p.Grants = authz.Grants{Orgs: map[uint32]authz.Membership{t.OrgID: {Role: authz.RoleAdmin}}}
		p.Policies = map[uint32]authz.OrgPolicy{t.OrgID: pol}
	default:
		return authz.Principal{}, ErrUnauthenticated
	}
	return p, nil
}

// MigrateLegacyTokens is migration step M2 (§12.2): every scaffold token without an owner gets its own
// service account "legacy: <name> #<id>" (kind legacy, role admin) and scopes_v2 mapped per §3.3, which narrows
// it (an ingest-only token keeps exactly ingest:write). Hashes are unchanged, so the tokens keep working. Then the
// api_tokens_owner_chk constraint is added. Idempotent.
//
// CLI hook (wire with M5, not before): "adnek migrate" runs postgres.Migrate, then
// iam.New(db, iam.Config{}).MigrateLegacyTokens. The constraint rejects tokens without an owner, so "token create"
// and "bootstrap" must create service accounts (M5) in the same release.
func (s *Service) MigrateLegacyTokens(ctx context.Context) (int, error) {
	toks, err := s.store.UnownedTokens(ctx)
	if err != nil {
		return 0, err
	}
	for i, t := range toks {
		scopes := authz.MapLegacyScopes(t.LegacyScopes)
		if scopes == nil {
			scopes = []authz.Permission{}
		}
		if err := s.store.AssignLegacyServiceAccount(ctx, t, fmt.Sprintf("legacy: %s #%d", t.Name, t.ID), scopes); err != nil {
			return i, fmt.Errorf("migrate legacy token %d: %w", t.ID, err)
		}
	}
	return len(toks), s.store.EnsureTokenOwnerConstraint(ctx)
}

type clientIPKey struct{}

// WithClientIP records the request's client address (trusted-proxy aware) for VerifyToken's network check.
func WithClientIP(ctx context.Context, ip netip.Addr) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

func clientIPFrom(ctx context.Context) netip.Addr {
	ip, _ := ctx.Value(clientIPKey{}).(netip.Addr)
	return ip
}

// inPrefixes reports whether ip lies in one of ps; an unknown address never does.
func inPrefixes(ps []netip.Prefix, ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && slices.ContainsFunc(ps, func(p netip.Prefix) bool { return p.Contains(ip) })
}
