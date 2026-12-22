package iam

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/adnek-com/adnek/internal/authz"
)

// Org administration (§2.2, §3.2). The caller checks members:manage etc. with authz; these methods enforce the
// hierarchy and removal invariants for every caller (KindSystem skips only the actor's role comparison).

// actorRole is the actor's org role; owner for the CLI.
func actorRole(actor authz.Principal, orgID uint32) (authz.OrgRole, bool) {
	if actor.Kind == authz.KindSystem {
		return authz.RoleOwner, true
	}
	m, ok := actor.Grants.Orgs[orgID]
	return m.Role, ok
}

// mayManage reports whether actor may change or remove a member holding target: only owners touch owners, and
// nobody touches a role above their own (§3.2).
func mayManage(actor authz.Principal, orgID uint32, target authz.OrgRole) bool {
	r, ok := actorRole(actor, orgID)
	if !ok {
		return false
	}
	if target == authz.RoleOwner {
		return r == authz.RoleOwner
	}
	return authz.CanAssign(r, target)
}

// Members lists the org's members.
func (s *Service) Members(ctx context.Context, orgID uint32) ([]Member, error) {
	return s.store.ListMembers(ctx, orgID)
}

// Membership returns a user's membership in org (ErrNotFound if none).
func (s *Service) Membership(ctx context.Context, orgID uint32, userID int64) (authz.Membership, error) {
	return s.store.Membership(ctx, orgID, userID)
}

// rolesAbove lists the org roles that role cannot assign.
func rolesAbove(role authz.OrgRole) []authz.OrgRole {
	var out []authz.OrgRole
	for _, r := range authz.OrgRoles {
		if !authz.CanAssign(role, r) {
			out = append(out, r)
		}
	}
	return out
}

// CheckMemberChange reports, without writing, whether actor may change a member holding old to m: a valid
// membership (ErrInvalidInput) that actor may hand out and take away (ErrForbidden). ChangeMember checks the same;
// a caller that writes something else first (a combined PATCH) checks up front so a refusal changes nothing.
func CheckMemberChange(actor authz.Principal, orgID uint32, old, m authz.Membership) error {
	if err := validMembership(m); err != nil {
		return err
	}
	if !mayManage(actor, orgID, old.Role) || !mayManage(actor, orgID, m.Role) {
		return ErrForbidden
	}
	return nil
}

// ChangeMember sets a member's role and visitor data flag. Only owners change owners or make owners; nobody
// assigns above their own role; the last owner stays (ErrLastOwner). A demotion revokes the member's open
// invitations whose role exceeds the new role (§2.2). Returns the previous membership.
func (s *Service) ChangeMember(ctx context.Context, actor authz.Principal, orgID uint32, userID int64, m authz.Membership) (authz.Membership, error) {
	old, err := s.store.Membership(ctx, orgID, userID)
	if err != nil {
		return authz.Membership{}, err
	}
	if err := CheckMemberChange(actor, orgID, old, m); err != nil {
		return old, err
	}
	if err := s.store.UpdateMembership(ctx, orgID, userID, m); err != nil {
		return old, err
	}
	if _, err := s.store.RevokeInvitationsBy(ctx, orgID, userID, rolesAbove(m.Role)); err != nil {
		return old, err
	}
	return old, nil
}

// Removal says what happens to the service accounts the removed member created: disabled (ReassignTo 0, the
// default) or reassigned to another member who holds service_accounts:manage and a role ≥ each account's.
type Removal struct{ ReassignTo int64 }

// RemoveMember removes a user from org (§2.2): revokes their personal tokens and open invitations there, disables
// or reassigns the service accounts they created, deletes the membership and its site grants, in one transaction.
func (s *Service) RemoveMember(ctx context.Context, actor authz.Principal, orgID uint32, userID int64, r Removal) (RemovalResult, error) {
	old, err := s.store.Membership(ctx, orgID, userID)
	if err != nil {
		return RemovalResult{}, err
	}
	if !mayManage(actor, orgID, old.Role) {
		return RemovalResult{}, ErrForbidden
	}
	if r.ReassignTo != 0 {
		if r.ReassignTo == userID {
			return RemovalResult{}, fmt.Errorf("%w: reassign to another member", ErrInvalidInput)
		}
		to, err := s.store.Membership(ctx, orgID, r.ReassignTo)
		if errors.Is(err, ErrNotFound) {
			return RemovalResult{}, fmt.Errorf("%w: reassign target is not a member", ErrInvalidInput)
		}
		if err != nil {
			return RemovalResult{}, err
		}
		sas, err := s.store.CreatedServiceAccounts(ctx, orgID, userID)
		if err != nil {
			return RemovalResult{}, err
		}
		manage := slices.Contains(to.Role.Permissions(to.VisitorData), authz.ServiceAccountsManage)
		for _, sa := range sas {
			if !manage || !authz.CanAssign(to.Role, sa.Role) {
				return RemovalResult{}, fmt.Errorf("%w: the new owner cannot manage service account %q", ErrInvalidInput, sa.Name)
			}
		}
	}
	return s.store.RemoveMember(ctx, orgID, userID, r.ReassignTo)
}

// SetMemberDisabled disables or re-enables a member's account (users.status, §5.4). A disabled user cannot sign in,
// their sessions end, and their tokens and OAuth grants are rejected while disabled; nothing is revoked, so enabling
// restores them. The status is account-wide, so the actor must manage the user in every org they belong to (the
// tenant boundary, as for MFA resets in §5.4). Nobody disables themselves or the last active owner of an org.
func (s *Service) SetMemberDisabled(ctx context.Context, actor authz.Principal, orgID uint32, userID int64, disabled bool) error {
	if _, err := s.store.Membership(ctx, orgID, userID); err != nil {
		return err
	}
	if actor.Kind != authz.KindSystem && actor.UserID == userID {
		return fmt.Errorf("%w: you cannot disable or enable yourself", ErrInvalidInput)
	}
	grants, _, err := s.store.UserGrants(ctx, userID)
	if err != nil {
		return err
	}
	for oid, m := range grants.Orgs {
		if mayManage(actor, oid, m.Role) && holdsMembersManage(actor, oid) {
			continue
		}
		if oid == orgID {
			return ErrForbidden
		}
		return fmt.Errorf("%w: they also belong to another organization; remove them from this one instead", ErrForbidden)
	}
	status := "active"
	if disabled {
		status = "disabled"
		for oid, m := range grants.Orgs {
			if m.Role != authz.RoleOwner {
				continue
			}
			members, err := s.store.ListMembers(authz.WithTenant(ctx, oid), oid) // the actor manages oid (checked above)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(members, func(o Member) bool {
				return o.Role == authz.RoleOwner && o.User.ID != userID && o.User.Status == "active"
			}) {
				return ErrLastOwner
			}
		}
	}
	if err := s.store.SetUserStatus(ctx, userID, status); err != nil {
		return err
	}
	if disabled {
		return s.store.RevokeUserSessions(ctx, userID, 0)
	}
	return nil
}

// holdsMembersManage reports whether actor holds members:manage in org (the CLI always does).
func holdsMembersManage(actor authz.Principal, orgID uint32) bool {
	if actor.Kind == authz.KindSystem {
		return true
	}
	m, ok := actor.Grants.Orgs[orgID]
	return ok && slices.Contains(m.Role.Permissions(m.VisitorData), authz.MembersManage)
}

// SetSiteGrant gives a member a site role on one site of org (grants only add access, §2.3).
func (s *Service) SetSiteGrant(ctx context.Context, actor authz.Principal, orgID, siteID uint32, userID int64, g authz.SiteGrant) error {
	if !g.Role.Valid() {
		return fmt.Errorf("%w: unknown site role %q", ErrInvalidInput, g.Role)
	}
	m, err := s.store.Membership(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if !mayManage(actor, orgID, m.Role) {
		return ErrForbidden
	}
	return s.store.UpsertSiteGrant(ctx, orgID, siteID, userID, g, actor.UserID)
}

// RemoveSiteGrant removes a member's site grant.
func (s *Service) RemoveSiteGrant(ctx context.Context, actor authz.Principal, orgID, siteID uint32, userID int64) error {
	m, err := s.store.Membership(ctx, orgID, userID)
	if err != nil {
		return err
	}
	if !mayManage(actor, orgID, m.Role) {
		return ErrForbidden
	}
	return s.store.DeleteSiteGrant(ctx, orgID, siteID, userID)
}

// Invitations lists the org's open invitations.
func (s *Service) Invitations(ctx context.Context, orgID uint32) ([]Invitation, error) {
	return s.store.ListInvitations(ctx, orgID)
}

// ServiceAccounts lists the org's service accounts.
func (s *Service) ServiceAccounts(ctx context.Context, orgID uint32) ([]ServiceAccount, error) {
	return s.store.ListServiceAccounts(ctx, orgID)
}

// ServiceAccount returns one service account of org.
func (s *Service) ServiceAccount(ctx context.Context, orgID uint32, id int64) (ServiceAccount, error) {
	return s.store.ServiceAccountByID(ctx, orgID, id)
}

// ServiceAccountPatch changes some fields; nil fields stay.
type ServiceAccountPatch struct {
	Name, Description *string
	Role              *authz.OrgRole
	VisitorData       *bool
	Disabled          *bool
	// Agents only: group label, supervisor and allowed networks (an empty list allows any network).
	Group            *string
	SupervisorUserID *int64
	AllowedCIDRs     *[]netip.Prefix
}

// UpdateServiceAccount applies p; the actor must be able to assign both the old and the new role. Legacy accounts
// (migration M2) can only be disabled or re-enabled. An agent's new role or supervisor is checked as on creation;
// assigning a supervisor lifts the suspension of an agent without one (UnsupervisedAgents).
func (s *Service) UpdateServiceAccount(ctx context.Context, actor authz.Principal, orgID uint32, id int64, p ServiceAccountPatch) (ServiceAccount, error) {
	sa, err := s.store.ServiceAccountByID(ctx, orgID, id)
	if err != nil {
		return ServiceAccount{}, err
	}
	r, _ := actorRole(actor, orgID)
	if !authz.CanAssign(r, sa.Role) {
		return ServiceAccount{}, ErrForbidden
	}
	if sa.Kind == "legacy" && (p.Name != nil || p.Description != nil || p.Role != nil || p.VisitorData != nil) {
		return ServiceAccount{}, fmt.Errorf("%w: legacy service accounts can only be disabled", ErrInvalidInput)
	}
	if p.Name != nil {
		if strings.TrimSpace(*p.Name) == "" {
			return ServiceAccount{}, fmt.Errorf("%w: name required", ErrInvalidInput)
		}
		sa.Name = strings.TrimSpace(*p.Name)
	}
	if p.Description != nil {
		sa.Description = *p.Description
	}
	if p.Role != nil {
		if !slices.Contains([]authz.OrgRole{authz.RoleAdmin, authz.RoleAnalyst, authz.RoleViewer, authz.RoleMember}, *p.Role) {
			return ServiceAccount{}, fmt.Errorf("%w: service accounts can be admin, analyst, viewer or member", ErrInvalidInput)
		}
		if !authz.CanAssign(r, *p.Role) {
			return ServiceAccount{}, ErrForbidden
		}
		sa.Role = *p.Role
	}
	if p.VisitorData != nil {
		sa.VisitorData = *p.VisitorData
	}
	if err := validMembership(authz.Membership{Role: sa.Role, VisitorData: sa.VisitorData}); err != nil {
		return ServiceAccount{}, err
	}
	if sa.Kind != "agent" && (p.Group != nil || p.SupervisorUserID != nil || p.AllowedCIDRs != nil) {
		return ServiceAccount{}, fmt.Errorf("%w: group, supervisor and allowed networks are for agents", ErrInvalidInput)
	}
	if p.Group != nil {
		if sa.Group = strings.TrimSpace(*p.Group); len(sa.Group) > 50 {
			return ServiceAccount{}, fmt.Errorf("%w: group has at most 50 characters", ErrInvalidInput)
		}
	}
	if p.SupervisorUserID != nil {
		sa.SupervisorUserID = *p.SupervisorUserID
	}
	if p.AllowedCIDRs != nil {
		sa.AllowedCIDRs = *p.AllowedCIDRs
		if len(sa.AllowedCIDRs) == 0 {
			sa.AllowedCIDRs = nil
		}
	}
	if sa.Kind == "agent" && (p.Role != nil || p.VisitorData != nil || p.SupervisorUserID != nil) {
		if err := s.checkAgent(ctx, orgID, sa.Role, sa.VisitorData, sa.SupervisorUserID); err != nil {
			return ServiceAccount{}, err
		}
	}
	if p.Disabled != nil {
		switch {
		case *p.Disabled && sa.DisabledAt == nil:
			now := s.now()
			sa.DisabledAt = &now
		case !*p.Disabled:
			sa.DisabledAt = nil
		}
	}
	return sa, s.store.UpdateServiceAccount(ctx, sa)
}

// DeleteServiceAccount deletes a service account and its tokens.
func (s *Service) DeleteServiceAccount(ctx context.Context, actor authz.Principal, orgID uint32, id int64) error {
	sa, err := s.store.ServiceAccountByID(ctx, orgID, id)
	if err != nil {
		return err
	}
	if r, _ := actorRole(actor, orgID); !authz.CanAssign(r, sa.Role) {
		return ErrForbidden
	}
	return s.store.DeleteServiceAccount(ctx, orgID, id)
}

// Policy returns the org's policy.
func (s *Service) Policy(ctx context.Context, orgID uint32) (authz.OrgPolicy, error) {
	return s.store.OrgPolicy(ctx, orgID)
}

// UpdatePolicy stores the P1 policy fields (§4.9 bounds: idle 15 min to 30 days, absolute 1 to 720 h, token
// lifetime 1 to 3650 days) and the MCP scope ceiling (authz.MCPCeilingAreas only, duplicates removed) and the
// data classes denied over MCP.
func (s *Service) UpdatePolicy(ctx context.Context, actor authz.Principal, orgID uint32, p authz.OrgPolicy) error {
	if p.SessionIdleMinutes < 15 || p.SessionIdleMinutes > 43200 || p.SessionMaxHours < 1 || p.SessionMaxHours > 720 ||
		p.TokenMaxDays < 1 || p.TokenMaxDays > 3650 {
		return fmt.Errorf("%w: session_idle_minutes 15-43200, session_max_hours 1-720, token_max_days 1-3650", ErrInvalidInput)
	}
	ceiling := make([]string, len(p.MCPScopeCeiling))
	for i, c := range p.MCPScopeCeiling {
		ceiling[i] = string(c)
	}
	var err error
	if p.MCPScopeCeiling, err = authz.ParseScopes(ceiling); err != nil {
		return fmt.Errorf("%w: mcp_scope_ceiling lists an unknown permission", ErrInvalidInput)
	}
	for _, c := range p.MCPScopeCeiling {
		if !slices.Contains(authz.MCPCeilingAreas, c) {
			return fmt.Errorf("%w: mcp_scope_ceiling takes stats:read, visits:read, config:write, sites:create, sites:manage, sites:delete, alerts:write, members:read, audit:read and members:invite only", ErrInvalidInput)
		}
	}
	deny := authz.Restrictions{DenyClasses: p.MCPDenyClasses} // the same class names as a credential's
	if err := deny.Validate(); err != nil {
		return fmt.Errorf("%w: mcp_deny_classes: %w", ErrInvalidInput, err)
	}
	p.MCPDenyClasses = deny.DenyClasses
	return s.store.UpdateOrgPolicy(ctx, orgID, p, actor.UserID)
}

// CreatorPrincipal is whoever created a stored object that acts without them (a public dashboard link), with their
// rights as of now and no credential: an active user with their current grants, or an enabled service account of
// orgID. ErrNotFound when they are gone or disabled, so what they left behind stops working with them.
func (s *Service) CreatorPrincipal(ctx context.Context, orgID uint32, userID, serviceAccountID int64) (authz.Principal, error) {
	switch {
	case userID != 0:
		u, err := s.store.UserByID(ctx, userID)
		if err != nil {
			return authz.Principal{}, err
		}
		if u.Status != "active" {
			return authz.Principal{}, ErrNotFound
		}
		g, pols, err := s.store.UserGrants(ctx, userID)
		if err != nil {
			return authz.Principal{}, err
		}
		return authz.Principal{Kind: authz.KindUser, UserID: userID, AAL: 2, Grants: g, Policies: pols}, nil
	case serviceAccountID != 0:
		sa, err := s.store.ServiceAccountByID(ctx, orgID, serviceAccountID)
		if err != nil {
			return authz.Principal{}, err
		}
		if sa.DisabledAt != nil || (sa.ExpiresAt != nil && !s.now().Before(*sa.ExpiresAt)) {
			return authz.Principal{}, ErrNotFound
		}
		g, pols, err := s.store.ServiceAccountGrants(ctx, sa.ID)
		if err != nil {
			return authz.Principal{}, err
		}
		return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: sa.ID, OrgID: orgID, Grants: g, Policies: pols}, nil
	}
	return authz.Principal{}, ErrNotFound
}
