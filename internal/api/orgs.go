package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// Org administration: members, invitations, service accounts and their tokens, org tokens,
// policies. The org is in the path; a caller without a membership in it gets 404, like for any invisible resource.

// OrgInput addresses an organization.
type OrgInput struct {
	OrgID uint32 `path:"org_id" doc:"Organization id"`
}

// MemberInput addresses a member.
type MemberInput struct {
	OrgID  uint32 `path:"org_id"`
	UserID int64  `path:"user_id"`
}

// MemberInfo is a member of an org.
type MemberInfo struct {
	UserID        int64                  `json:"user_id"`
	Email         string                 `json:"email"`
	Name          string                 `json:"name"`
	Role          string                 `json:"role"`
	VisitorData   bool                   `json:"visitor_data"`
	EmailVerified bool                   `json:"email_verified"`
	MFA           bool                   `json:"mfa" doc:"Has a passkey or authenticator app"`
	Disabled      bool                   `json:"disabled"`
	LastLoginAt   *time.Time             `json:"last_login_at"`
	JoinedAt      time.Time              `json:"joined_at"`
	SiteGrants    []iam.InvitedSiteGrant `json:"site_grants" nullable:"false" doc:"Site roles on top of the org role"`
}

// InvitationInfo is an open invitation.
type InvitationInfo struct {
	ID          int64                  `json:"id"`
	Email       string                 `json:"email"`
	Role        string                 `json:"role"`
	VisitorData bool                   `json:"visitor_data"`
	SiteGrants  []iam.InvitedSiteGrant `json:"site_grants" nullable:"false"`
	Delivery    string                 `json:"delivery" enum:"email,link" doc:"email: sent by adnek (verifies the address); link: shown to the inviter (no SMTP)"`
	InvitedBy   int64                  `json:"invited_by,omitempty"`
	CreatedAt   time.Time              `json:"created_at"`
	ExpiresAt   time.Time              `json:"expires_at"`
}

func invitationInfo(i iam.Invitation) InvitationInfo {
	g := i.SiteGrants
	if g == nil {
		g = []iam.InvitedSiteGrant{}
	}
	return InvitationInfo{ID: i.ID, Email: i.Email, Role: string(i.Role), VisitorData: i.VisitorData, SiteGrants: g,
		Delivery: i.Delivery, InvitedBy: i.InvitedBy, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt}
}

// ServiceAccountInfo is a service account.
type ServiceAccountInfo struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Kind        string     `json:"kind" enum:"integration,agent,ci,legacy"`
	Role        string     `json:"role"`
	VisitorData bool       `json:"visitor_data"`
	Disabled    bool       `json:"disabled"`
	CreatedBy   int64      `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	// Agents (kind agent).
	Group            string   `json:"group" doc:"Agent group label, e.g. paperclip; empty for none"`
	SupervisorUserID int64    `json:"supervisor_user_id,omitempty" doc:"The member who answers for the agent; absent once that user is deleted"`
	AllowedCIDRs     []string `json:"allowed_cidrs" doc:"Networks its tokens work from; null = any"`
	Unsupervised     bool     `json:"unsupervised" doc:"Agents: suspended because no supervisor answers for it (none assigned, or removed, disabled or without the agent's role); its tokens are refused with 403 agent_unsupervised until an owner or admin assigns one"`
	// WriteWithoutConfirmation: setWriteWithoutConfirmation (approvals.go).
	WriteWithoutConfirmation bool `json:"write_without_confirmation" doc:"Its MCP changes that need a confirmation (T1) run directly; approvals (T2) stay. Owners set it."`
}

func saInfo(sa iam.ServiceAccount) ServiceAccountInfo {
	var cidrs []string
	for _, p := range sa.AllowedCIDRs {
		cidrs = append(cidrs, p.String())
	}
	return ServiceAccountInfo{ID: sa.ID, Name: sa.Name, Description: sa.Description, Kind: sa.Kind, Role: string(sa.Role),
		VisitorData: sa.VisitorData, Disabled: sa.DisabledAt != nil, CreatedBy: sa.CreatedBy, CreatedAt: sa.CreatedAt, ExpiresAt: sa.ExpiresAt,
		Group: sa.Group, SupervisorUserID: sa.SupervisorUserID, AllowedCIDRs: cidrs, WriteWithoutConfirmation: sa.WriteWithoutConfirmation}
}

// parseCIDRs parses allowed_cidrs (a bare address is its /32 or /128); an empty list is nil (any network).
func parseCIDRs(in []string) ([]netip.Prefix, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("allowed_cidrs: %s is not a network, e.g. 203.0.113.0/24", s))
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// AgentRef names an agent.
type AgentRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// unsupervised returns the IDs of org's suspended agents (iam.UnsupervisedAgents).
func (h *handlers) unsupervised(ctx context.Context, orgID uint32) (map[int64]bool, error) {
	list, err := h.o.IAM.UnsupervisedAgents(ctx, orgID)
	if err != nil {
		return nil, iamError(ctx, err)
	}
	ids := make(map[int64]bool, len(list))
	for _, sa := range list {
		ids[sa.ID] = true
	}
	return ids, nil
}

// watchAgents notes the suspended agents of userID's orgs before a change of that member (iam.WatchAgents). The
// returned func, called once the change has happened, audits every agent it suspended or resumed in its own org
// (service_account.suspended / .resumed with reason: member_removed, member_disabled, member_enabled,
// member_role_changed) and returns the agents of orgID it suspended. A failed lookup is logged, not returned: the
// change itself has happened.
func (h *handlers) watchAgents(ctx context.Context, userID int64) func(orgID uint32, reason string) []AgentRef {
	w, err := h.o.IAM.WatchAgents(ctx, userID)
	return func(orgID uint32, reason string) []AgentRef {
		out := []AgentRef{}
		var changes []iam.AgentChange
		if err == nil {
			changes, err = w(ctx)
		}
		if err != nil {
			slog.ErrorContext(ctx, "agent suspensions", "err", err)
			return out
		}
		for _, c := range changes {
			action := "service_account.resumed"
			if c.Suspended {
				action = "service_account.suspended"
				if c.OrgID == orgID {
					out = append(out, AgentRef{ID: c.Agent.ID, Name: c.Agent.Name})
				}
			}
			h.audit(authz.WithTenant(ctx, c.OrgID), audit.Event{OrgID: c.OrgID, Action: action, TargetType: "service_account",
				TargetID: itoa(c.Agent.ID), Details: map[string]any{"reason": reason, "supervisor_user_id": c.Agent.SupervisorUserID}})
		}
		return out
	}
}

// PolicyFields are the P1 org policy fields (§4.9 org_policies).
type PolicyFields struct {
	MFARequired            bool     `json:"mfa_required" doc:"Members need a passkey or authenticator app; their tokens answer 403 mfa_required until they enrol"`
	SessionIdleMinutes     int      `json:"session_idle_minutes" minimum:"15" maximum:"43200" doc:"Idle timeout for this organization"`
	SessionMaxHours        int      `json:"session_max_hours" minimum:"1" maximum:"720" doc:"Re-authentication after this many hours"`
	TokenMaxDays           int      `json:"token_max_days" minimum:"1" maximum:"3650" doc:"Maximum token lifetime"`
	AllowNonExpiringTokens bool     `json:"allow_non_expiring_tokens" doc:"Service tokens may never expire"`
	MCPEnabled             bool     `json:"mcp_enabled" doc:"MCP clients may connect, with any credential: OAuth, personal and service tokens, stdio"`
	MCPScopeCeiling        []string `json:"mcp_scope_ceiling" required:"false" nullable:"false" doc:"The most any MCP client may do, whatever its credential (OAuth, personal or service token, stdio): permission strings, hierarchy-aware like token scopes, e.g. stats:read (reports), visits:read (visitor-level data), config:write (goals, funnels, segments, dashboards, annotations), sites:create, sites:manage, sites:delete, alerts:write, members:read, audit:read, members:invite (invite_member, after an approval). New organizations: [stats:read]. Omitted in a PUT = unchanged."`
	MCPDenyClasses         []string `json:"mcp_deny_classes" required:"false" nullable:"false" doc:"Data classes no MCP client may read, whatever its credential and the ceiling: visitor (single visits and visitor-level dimensions), commerce (orders, revenue, refunds, products, subscriptions), error_text (error messages, stack traces, error type names and routes). Default none. Omitted in a PUT = unchanged."`
}

func policyFields(p authz.OrgPolicy) PolicyFields {
	ceiling := make([]string, len(p.MCPScopeCeiling))
	for i, c := range p.MCPScopeCeiling {
		ceiling[i] = string(c)
	}
	return PolicyFields{MFARequired: p.MFARequired, SessionIdleMinutes: p.SessionIdleMinutes, SessionMaxHours: p.SessionMaxHours,
		TokenMaxDays: p.TokenMaxDays, AllowNonExpiringTokens: p.AllowNonExpiringTokens, MCPEnabled: p.MCPEnabled,
		MCPScopeCeiling: ceiling, MCPDenyClasses: append([]string{}, p.MCPDenyClasses...)}
}

// roleDescriptions are the role picker texts (§3.1).
var roleDescriptions = map[string]string{
	"owner":      "Everything, including security settings, billing and deleting the organisation. Every organisation has at least one owner.",
	"admin":      "Manages websites, apps, members, service accounts and integrations. Cannot change security settings (MFA, SSO, sessions) or delete the organisation.",
	"analyst":    "Sees all reports of all websites and apps and builds goals, funnels, segments, dashboards, alerts and scheduled reports. Cannot change tracking settings or members.",
	"viewer":     "Sees all reports and dashboards of all websites and apps. Can save personal segments and dashboards.",
	"member":     "Belongs to the organisation but only sees the websites and apps that are shared with them individually.",
	"billing":    "Manages plan, invoices and payment details. Sees no analytics data.",
	"site_admin": "For this website or app: everything an Analyst can do, plus tracking settings, exclusions and visitor-level data.",
}

func registerOrgs(api huma.API, h *handlers) {
	org := func(id uint32) authz.Resource { return authz.Org(id) }

	huma.Register(api, op(huma.Operation{
		OperationID: "listRoles", Method: http.MethodGet, Path: "/api/v1/roles", Summary: "Built-in roles and their permissions", Tags: []string{"members"},
	}, permAuthenticated, false), func(context.Context, *struct{}) (*RolesOutput, error) {
		out := &RolesOutput{}
		add := func(id, level string, perms []authz.Permission, vd []authz.Permission) {
			ri := RoleInfo{ID: id, Level: level, Description: roleDescriptions[id], Permissions: []string{}, VisitorDataAdds: []string{}}
			for _, p := range perms {
				ri.Permissions = append(ri.Permissions, string(p))
			}
			for _, p := range vd {
				if !slices.Contains(perms, p) {
					ri.VisitorDataAdds = append(ri.VisitorDataAdds, string(p))
				}
			}
			out.Body.Roles = append(out.Body.Roles, ri)
		}
		for _, r := range authz.OrgRoles {
			add(string(r), "org", r.Permissions(false), r.Permissions(true))
		}
		for _, r := range authz.SiteRoles {
			id := string(r)
			if r != authz.SiteRoleAdmin {
				id = "site_" + id
			}
			add(id, "site", r.Permissions(false), r.Permissions(true))
		}
		for i := range out.Body.Roles {
			if d, ok := roleDescriptions[strings.TrimPrefix(out.Body.Roles[i].ID, "site_")]; ok && out.Body.Roles[i].Description == "" {
				out.Body.Roles[i].Description = "For this website or app: " + strings.ToLower(d[:1]) + d[1:]
			}
		}
		return out, nil
	})

	// Members.
	huma.Register(api, op(huma.Operation{
		OperationID: "listMembers", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/members", Summary: "List members", Tags: []string{"members"},
	}, string(authz.MembersRead), false), func(ctx context.Context, in *OrgInput) (*MembersOutput, error) {
		if _, err := h.require(ctx, authz.MembersRead, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.Members(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &MembersOutput{}
		out.Body.Members = make([]MemberInfo, len(list))
		for i, m := range list {
			out.Body.Members[i] = MemberInfo{UserID: m.User.ID, Email: m.User.Email, Name: m.User.Name, Role: string(m.Role),
				VisitorData: m.VisitorData, EmailVerified: m.User.EmailVerifiedAt != nil, MFA: m.HasMFA, Disabled: m.User.Status != "active",
				LastLoginAt: m.User.LastLoginAt, JoinedAt: m.CreatedAt, SiteGrants: m.SiteGrants}
			if m.SiteGrants == nil {
				out.Body.Members[i].SiteGrants = []iam.InvitedSiteGrant{}
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMember", Method: http.MethodPatch, Path: "/api/v1/orgs/{org_id}/members/{user_id}",
		Summary: "Change a member's role, visitor data or status", Tags: []string{"members"},
		Description: "You can assign roles up to your own; only owners change or create owners. Changing an owner or your own role " +
			"needs step-up and notifies all owners. A demotion revokes the member's open invitations above the new role. " +
			"Applies to the member's tokens on their next request. disabled: true signs the person out everywhere and blocks " +
			"sign-in, their tokens and connected apps until disabled: false; it applies to their whole account, so it needs the " +
			"right to manage them in every organization they belong to. Nobody disables themselves or the last active owner (409). " +
			"Agents the member supervises are suspended while they are disabled or their role no longer covers the agent's (audited as " +
			"service_account.suspended in each organization of the agent, and service_account.resumed when that ends); their tokens " +
			"are refused with 403 agent_unsupervised until a new supervisor is assigned.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *UpdateMemberInput) (*struct{}, error) {
		p, old, err := h.memberTarget(ctx, in.OrgID, in.UserID, in.Body.Role != nil && *in.Body.Role == string(authz.RoleOwner))
		if err != nil {
			return nil, err
		}
		m := old
		if in.Body.Role != nil {
			m.Role = authz.OrgRole(*in.Body.Role)
		}
		set(&m.VisitorData, in.Body.VisitorData)
		change := in.Body.Role != nil || in.Body.VisitorData != nil
		if d := in.Body.Disabled; d != nil {
			// Disabling commits on its own: refuse the role part first, so a refused PATCH changes nothing.
			// ponytail: a store failure of the role change still leaves the status changed; one iam transaction if it matters.
			if change {
				if err := iam.CheckMemberChange(p, in.OrgID, old, m); err != nil {
					return nil, iamError(ctx, err)
				}
			}
			agents := h.watchAgents(ctx, in.UserID) // the account counts in all their orgs
			if err := h.o.IAM.SetMemberDisabled(ctx, p, in.OrgID, in.UserID, *d); err != nil {
				return nil, iamError(ctx, err)
			}
			action := "member.enabled"
			if *d {
				action = "member.disabled"
			}
			h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: action, TargetType: "user", TargetID: itoa(in.UserID), Details: map[string]any{"role": old.Role}})
			agents(in.OrgID, strings.Replace(action, ".", "_", 1))
			if old.Role == authz.RoleOwner {
				h.notifyOwners(ctx, in.OrgID, ownerChanged(action))
			}
			if !change {
				return nil, nil
			}
		}
		agents := h.watchAgents(ctx, in.UserID)
		if _, err := h.o.IAM.ChangeMember(ctx, p, in.OrgID, in.UserID, m); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "member.role_changed", TargetType: "user", TargetID: itoa(in.UserID),
			Details: map[string]any{"from": old.Role, "to": m.Role, "visitor_data": m.VisitorData}})
		agents(in.OrgID, "member_role_changed")
		if old.Role == authz.RoleOwner || m.Role == authz.RoleOwner {
			h.notifyOwners(ctx, in.OrgID, mail.Notice{
				EN: "The owners of an adnek organisation changed: a member's role changed from " + string(old.Role) + " to " + string(m.Role) + ".",
				DE: "Die Inhaber einer adnek-Organisation haben sich geändert: Die Rolle eines Mitglieds wechselte von " + string(old.Role) + " zu " + string(m.Role) + ".",
			})
		}
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "removeMember", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/members/{user_id}",
		Summary: "Remove a member", Tags: []string{"members"},
		Description: "Revokes the member's personal tokens and open invitations in this organization and removes their site grants. " +
			"Service accounts they created are disabled, or reassigned to reassign_to (a member who can manage service accounts). " +
			"Agents the member supervised are suspended and listed in unsupervised_agents (audited as service_account.suspended): " +
			"their tokens are refused with 403 agent_unsupervised until an owner or admin assigns a new supervisor; assign one first to " +
			"keep them working. The last owner cannot be removed (409).",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *RemoveMemberInput) (*RemovalOutput, error) {
		p, old, err := h.memberTarget(ctx, in.OrgID, in.UserID, false)
		if err != nil {
			return nil, err
		}
		agents := h.watchAgents(ctx, in.UserID)
		res, err := h.o.IAM.RemoveMember(ctx, p, in.OrgID, in.UserID, iam.Removal{ReassignTo: in.ReassignTo})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "member.removed", TargetType: "user", TargetID: itoa(in.UserID),
			Details: map[string]any{"role": old.Role, "tokens_revoked": res.TokensRevoked, "invitations_revoked": res.InvitationsRevoked,
				"service_accounts": res.ServiceAccounts, "reassigned_to": in.ReassignTo}})
		if old.Role == authz.RoleOwner {
			h.notifyOwners(ctx, in.OrgID, mail.Notice{EN: "An owner was removed from an adnek organisation you own.",
				DE: "Aus einer eigenen adnek-Organisation wurde ein Inhaber entfernt."})
		}
		out := &RemovalOutput{}
		out.Body.TokensRevoked, out.Body.InvitationsRevoked, out.Body.ServiceAccounts = res.TokensRevoked, res.InvitationsRevoked, res.ServiceAccounts
		if out.Body.ServiceAccounts == nil {
			out.Body.ServiceAccounts = []int64{}
		}
		out.Body.UnsupervisedAgents = agents(in.OrgID, "member_removed")
		out.Body.ServiceAccountsAction = "disabled"
		if in.ReassignTo != 0 {
			out.Body.ServiceAccountsAction = "reassigned"
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "setMemberSiteGrant", Method: http.MethodPut, Path: "/api/v1/orgs/{org_id}/members/{user_id}/sites/{site_id}",
		DefaultStatus: http.StatusNoContent, Summary: "Give a member a role on one site", Tags: []string{"members"},
		Description: "Site grants only add access to the org role (give role member to restrict someone to some sites).",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *SiteGrantInput) (*struct{}, error) {
		p, _, err := h.memberTarget(ctx, in.OrgID, in.UserID, false)
		if err != nil {
			return nil, err
		}
		if err := h.orgSite(ctx, in.OrgID, in.SiteID); err != nil {
			return nil, err
		}
		g := authz.SiteGrant{OrgID: in.OrgID, Role: authz.SiteRole(in.Body.Role), VisitorData: in.Body.VisitorData}
		if err := h.o.IAM.SetSiteGrant(ctx, p, in.OrgID, in.SiteID, in.UserID, g); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, SiteID: in.SiteID, Action: "member.site_grant_set", TargetType: "user", TargetID: itoa(in.UserID),
			Details: map[string]any{"role": g.Role, "visitor_data": g.VisitorData}})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "removeMemberSiteGrant", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/members/{user_id}/sites/{site_id}",
		DefaultStatus: http.StatusNoContent, Summary: "Remove a member's site role", Tags: []string{"members"},
	}, string(authz.MembersManage), false), func(ctx context.Context, in *SiteGrantRef) (*struct{}, error) {
		p, _, err := h.memberTarget(ctx, in.OrgID, in.UserID, false)
		if err != nil {
			return nil, err
		}
		if err := h.o.IAM.RemoveSiteGrant(ctx, p, in.OrgID, in.SiteID, in.UserID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, SiteID: in.SiteID, Action: "member.site_grant_removed", TargetType: "user", TargetID: itoa(in.UserID)})
		return nil, nil
	})

	// Invitations.
	huma.Register(api, op(huma.Operation{
		OperationID: "listInvitations", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/invitations", Summary: "List open invitations", Tags: []string{"invitations"},
	}, string(authz.MembersManage), false), func(ctx context.Context, in *OrgInput) (*InvitationsOutput, error) {
		if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.Invitations(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &InvitationsOutput{}
		out.Body.Invitations = make([]InvitationInfo, len(list))
		for i, inv := range list {
			out.Body.Invitations[i] = invitationInfo(inv)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createInvitation", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/invitations", DefaultStatus: http.StatusCreated,
		Summary: "Invite someone", Tags: []string{"invitations"},
		Description: "With SMTP the invitation is emailed (accepting it verifies the address); if sending fails it is not saved (503). Without SMTP invite_url is returned once " +
			"for you to pass on; the invitee's address then stays unverified. You can invite up to your own role; inviting an owner " +
			"is session only with step-up. 50 per organization per day.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *CreateInvitationInput) (*CreatedInvitationOutput, error) {
		p, err := h.require(ctx, authz.MembersManage, org(in.OrgID), ownerStepUp(authz.OrgRole(in.Body.Role))...)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, url, err := h.invite(ctx, p, iam.NewInvitation{OrgID: in.OrgID, Email: in.Body.Email, Role: authz.OrgRole(in.Body.Role),
			VisitorData: in.Body.VisitorData, SiteGrants: in.Body.SiteGrants,
			TTL: time.Duration(in.Body.ExpiresInDays) * 24 * time.Hour}, false, nil)
		if err != nil {
			return nil, err
		}
		out := &CreatedInvitationOutput{}
		out.Body.Invitation, out.Body.InviteURL = invitationInfo(inv), url
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "resendInvitation", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/invitations/{id}/resend",
		Summary: "Send an invitation again with a new link", Tags: []string{"invitations"},
		Description: "Replaces the invitation's link (the old one stops working) and restarts its 7-day expiry. With SMTP it is " +
			"emailed again (delivery link is 422); without SMTP delivery link returns invite_url once to pass on, and the address " +
			"then stays unverified. You become the inviter, so you can resend only up to your own role; resending an owner " +
			"invitation is session only with step-up. 3 per invitation per hour; resends count towards the 50 invitations per " +
			"organization per day.",
	}, string(authz.MembersManage), false), func(ctx context.Context, in *ResendInvitationInput) (*CreatedInvitationOutput, error) {
		p, err := h.require(ctx, authz.MembersManage, org(in.OrgID))
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.Invitations(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if i := slices.IndexFunc(list, func(inv iam.Invitation) bool { return inv.ID == in.ID }); i >= 0 {
			if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID), ownerStepUp(list[i].Role)...); err != nil {
				return nil, err
			}
		}
		delivery := ""
		if in.Body != nil {
			delivery = in.Body.Delivery
		}
		switch {
		case delivery == "" && mail.Enabled(h.o.Mail):
			delivery = "email"
		case delivery == "":
			delivery = "link"
		case delivery == "email" && !mail.Enabled(h.o.Mail):
			return nil, huma.Error422UnprocessableEntity("email is not configured on this server; use delivery link")
		case delivery == "link" && mail.Enabled(h.o.Mail):
			// SEC-01: with SMTP the invitation must reach the address itself; a link handed to the inviter would let
			// anyone create an account for an address they don't own.
			return nil, huma.Error422UnprocessableEntity("this server sends invitations by email; use delivery email")
		}
		now, orgKey, invKey := time.Now(), itoa(int64(in.OrgID)), itoa(int64(in.OrgID))+":"+itoa(in.ID)
		if ra, b := h.resends.Blocked(invKey, now); b {
			return nil, rateLimited(ra)
		}
		if ra, b := h.invites.Blocked(orgKey, now); b {
			return nil, rateLimited(ra)
		}
		tok, inv, err := h.o.IAM.ResendInvitation(ctx, p, in.OrgID, in.ID, delivery)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.resends.Add(invKey, now)
		h.invites.Add(orgKey, now)
		url := h.link("/invite", tok)
		out := &CreatedInvitationOutput{}
		out.Body.Invitation = invitationInfo(inv)
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.resent", TargetType: "invitation", TargetID: itoa(inv.ID),
			Details: map[string]any{"email": inv.Email, "role": inv.Role, "delivery": delivery}})
		if delivery == "link" {
			out.Body.InviteURL = url
		} else if err := h.mailInvite(ctx, p, inv, url); err != nil {
			return nil, huma.Error503ServiceUnavailable("the invitation email could not be sent; try again later")
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeInvitation", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/invitations/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Revoke an invitation", Tags: []string{"invitations"},
	}, string(authz.MembersManage), false), func(ctx context.Context, in *OrgObjectInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.MembersManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.RevokeInvitation(ctx, in.OrgID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.revoked", TargetType: "invitation", TargetID: itoa(in.ID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getInvitation", Method: http.MethodGet, Path: "/api/v1/invitations/{token}",
		Summary: "Preview an invitation", Tags: []string{"invitations"},
		Description: "For the accept page: organization, role and invited address. Unknown, used, revoked and expired links are 404.",
	}, permPublic, false), func(ctx context.Context, in *InvitationTokenInput) (*InvitationPreviewOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, err := h.o.IAM.Invitation(ctx, in.Token)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &InvitationPreviewOutput{}
		out.Body.OrgName, out.Body.Email, out.Body.Role, out.Body.ExpiresAt = h.orgName(ctx, inv.OrgID), inv.Email, string(inv.Role), inv.ExpiresAt
		if _, err := h.o.IAM.UserByEmail(ctx, inv.Email); err == nil {
			out.Body.AccountExists = true
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "acceptInvitation", Method: http.MethodPost, Path: "/api/v1/invitations/{token}/accept",
		Summary: "Accept an invitation", Tags: []string{"invitations"},
		Description: "Signed in as the invited address: joins the organization. Not signed in: creates the account with name and " +
			"password and signs it in (409 if an account with that address exists; sign in first). The inviter must still be allowed " +
			"to grant the role, else the invitation is void (404). A copied-link invitation does not verify the address; an " +
			"unverified user who already belongs to an organization must verify it first (403 email_not_verified).",
	}, permPublic, false), func(ctx context.Context, in *AcceptInvitationInput) (*AcceptOutput, error) {
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		inv, err := h.o.IAM.Invitation(ctx, in.Token)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &AcceptOutput{}
		out.Body.OrgID = inv.OrgID
		if p, ok := authz.FromContext(ctx); ok {
			if p.Cred.Type != authz.CredSession {
				return nil, decisionError(authz.Decision{Outcome: authz.Forbidden, Reason: authz.ReasonSessionRequired})
			}
			if err := h.o.IAM.AcceptInvitation(ctx, in.Token, p.UserID); err != nil {
				return nil, iamError(ctx, err)
			}
			h.audit(ctx, audit.Event{OrgID: inv.OrgID, Action: "invitation.accepted", TargetType: "invitation", TargetID: itoa(inv.ID)})
			return out, nil
		}
		if _, err := h.o.IAM.UserByEmail(ctx, inv.Email); err == nil {
			return nil, problem(http.StatusConflict, "account_exists", "an account with this address exists; sign in and accept again")
		}
		u, err := h.o.IAM.CreateUser(ctx, iam.NewUser{Email: inv.Email, Name: in.Body.Name, Password: in.Body.Password})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if err := h.o.IAM.AcceptInvitation(ctx, in.Token, u.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: inv.OrgID, ActorType: audit.ActorUser, ActorID: u.ID, ActorLabel: u.Email, Action: "invitation.accepted",
			TargetType: "invitation", TargetID: itoa(inv.ID), Details: map[string]any{"new_user": true}})
		res, err := h.o.IAM.LoginPassword(ctx, u.Email, in.Body.Password, client(ctx))
		if err == nil && res.Session != nil {
			out.SetCookie = sessionOut(*res.Session).SetCookie
		}
		return out, nil
	})

	// Service accounts and their tokens.
	huma.Register(api, op(huma.Operation{
		OperationID: "listServiceAccounts", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/service-accounts",
		Summary: "List service accounts", Tags: []string{"service-accounts"},
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *OrgInput) (*ServiceAccountsOutput, error) {
		if _, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ServiceAccounts(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		suspended, err := h.unsupervised(ctx, in.OrgID)
		if err != nil {
			return nil, err
		}
		out := &ServiceAccountsOutput{}
		out.Body.ServiceAccounts = make([]ServiceAccountInfo, len(list))
		for i, sa := range list {
			out.Body.ServiceAccounts[i] = saInfo(sa)
			out.Body.ServiceAccounts[i].Unsupervised = suspended[sa.ID]
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createServiceAccount", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/service-accounts", DefaultStatus: http.StatusCreated,
		Summary: "Create a service account", Tags: []string{"service-accounts"},
		Description: "A non-human principal (CI, integration, autonomous agent) with a role up to admin and at most your own. Session only, step-up.",
	}, string(authz.ServiceAccountsManage), true), func(ctx context.Context, in *CreateServiceAccountInput) (*ServiceAccountOutput, error) {
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		b := in.Body
		cidrs, err := parseCIDRs(b.AllowedCIDRs)
		if err != nil {
			return nil, err
		}
		sa, err := h.o.IAM.CreateServiceAccount(ctx, p, iam.NewServiceAccount{OrgID: in.OrgID, Name: b.Name, Description: b.Description,
			Kind: b.Kind, Role: authz.OrgRole(b.Role), VisitorData: b.VisitorData,
			Group: b.Group, SupervisorUserID: b.SupervisorUserID, AllowedCIDRs: cidrs})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		details := map[string]any{"role": sa.Role, "kind": sa.Kind}
		if sa.Kind == "agent" {
			details["group"], details["supervisor_user_id"], details["allowed_cidrs"] = sa.Group, sa.SupervisorUserID, saInfo(sa).AllowedCIDRs
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "service_account.created", TargetType: "service_account", TargetID: itoa(sa.ID),
			Details: details})
		return &ServiceAccountOutput{Body: saInfo(sa)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateServiceAccount", Method: http.MethodPatch, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}",
		Summary: "Change, disable or enable a service account", Tags: []string{"service-accounts"},
		Description: "Changing role or granting visitor_data needs a session with step-up, as creating the account does. " +
			"Agents: group, supervisor_user_id and allowed_cidrs (an empty list allows any network) follow the rules of " +
			"creation. Every change of an agent needs a session with step-up, as creating one does, except only disabling " +
			"it. Assigning a supervisor to a suspended agent (unsupervised) lifts the suspension (audited as " +
			"service_account.resumed).",
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *UpdateServiceAccountInput) (*ServiceAccountOutput, error) {
		b := in.Body
		agentFields := b.Group != nil || b.SupervisorUserID != nil || b.AllowedCIDRs != nil
		// Widening rights needs what creating the account needed: a role (or visitor data) handed out over a token
		// would let a leaked token quietly raise an integration account it does not own.
		sensitive := agentFields || b.Role != nil || (b.VisitorData != nil && *b.VisitorData)
		var flags []authz.Flag
		if sensitive {
			flags = append(flags, authz.Sensitive)
		}
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), flags...)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		onlyDisable := b.Disabled != nil && *b.Disabled && b.Name == nil && b.Description == nil && b.Role == nil && b.VisitorData == nil
		if !sensitive && !onlyDisable { // any other change of an agent is sensitive too; stopping it is not
			sa, err := h.o.IAM.ServiceAccount(ctx, in.OrgID, in.ID)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			if sa.Kind == "agent" {
				if p, err = h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), authz.Sensitive); err != nil {
					return nil, err
				}
			}
		}
		patch := iam.ServiceAccountPatch{Name: b.Name, Description: b.Description, VisitorData: b.VisitorData, Disabled: b.Disabled,
			Group: b.Group, SupervisorUserID: b.SupervisorUserID}
		if b.Role != nil {
			r := authz.OrgRole(*b.Role)
			patch.Role = &r
		}
		if b.AllowedCIDRs != nil {
			cidrs, err := parseCIDRs(b.AllowedCIDRs)
			if err != nil {
				return nil, err
			}
			patch.AllowedCIDRs = &cidrs
		}
		before, err := h.unsupervised(ctx, in.OrgID)
		if err != nil {
			return nil, err
		}
		sa, err := h.o.IAM.UpdateServiceAccount(ctx, p, in.OrgID, in.ID, patch)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := saInfo(sa)
		details := map[string]any{"role": sa.Role, "disabled": sa.DisabledAt != nil}
		if sa.Kind == "agent" {
			details["group"], details["supervisor_user_id"], details["allowed_cidrs"] = sa.Group, sa.SupervisorUserID, out.AllowedCIDRs
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "service_account.updated", TargetType: "service_account", TargetID: itoa(sa.ID),
			Details: details})
		if sa.Kind == "agent" {
			after, err := h.unsupervised(ctx, in.OrgID)
			if err != nil {
				return nil, err
			}
			out.Unsupervised = after[sa.ID]
			if before[sa.ID] && !after[sa.ID] {
				h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "service_account.resumed", TargetType: "service_account", TargetID: itoa(sa.ID),
					Details: map[string]any{"supervisor_user_id": sa.SupervisorUserID}})
			}
		}
		return &ServiceAccountOutput{Body: out}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "deleteServiceAccount", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}",
		DefaultStatus: http.StatusNoContent, Summary: "Delete a service account and its tokens", Tags: []string{"service-accounts"},
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *OrgObjectInput) (*struct{}, error) {
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID))
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.o.IAM.DeleteServiceAccount(ctx, p, in.OrgID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "service_account.deleted", TargetType: "service_account", TargetID: itoa(in.ID)})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listServiceAccountTokens", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}/tokens",
		Summary: "List a service account's tokens", Tags: []string{"service-accounts"},
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *OrgObjectInput) (*TokensOutput, error) {
		if _, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if _, err := h.o.IAM.ServiceAccount(ctx, in.OrgID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{OrgID: in.OrgID, ServiceAccountID: in.ID})
		return tokensOut(ctx, list, err)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "createServiceAccountToken", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}/tokens",
		DefaultStatus: http.StatusCreated, Summary: "Create a service token", Tags: []string{"service-accounts"},
		Description: "A service token (adks_) with scopes up to the service account's permissions. Default lifetime 90 days, " +
			"at most 90 days for agents; never_expires only if the organization allows it (audited). The secret is shown once. " +
			"Session only, step-up.",
	}, string(authz.ServiceAccountsManage), true), func(ctx context.Context, in *CreateServiceTokenInput) (*CreatedTokenOutput, error) {
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		if err := h.checkTokenSites(ctx, in.OrgID, in.Body.SiteIDs); err != nil {
			return nil, err
		}
		req, err := in.Body.request(in.OrgID)
		if err != nil {
			return nil, err
		}
		req.NeverExpires = in.Body.NeverExpires
		if oc := in.Body.OAuthClient; oc != nil {
			if req.ClientJWKS, err = oc.jwks(); err != nil {
				return nil, err
			}
			req.OAuthClient = true
		}
		plain, t, err := h.o.IAM.CreateServiceToken(ctx, p, in.ID, req)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "token.created", TargetType: "token", TargetID: itoa(t.ID),
			Details: tokenAudit(t, map[string]any{"service_account_id": in.ID})})
		return &CreatedTokenOutput{Body: createdToken(t, plain)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "rotateServiceAccountClient", Method: http.MethodPost,
		Path:    "/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}/rotate",
		Summary: "Rotate an agent's OAuth client credential", Tags: []string{"service-accounts"},
		Description: "Gives the OAuth client a new client secret (shown once) or, with jwks, new public keys; the client_id, scopes " +
			"and restrictions stay. Access tokens issued with the old credential stop working at once. Session only, step-up.",
	}, string(authz.ServiceAccountsManage), true), func(ctx context.Context, in *RotateClientInput) (*CreatedTokenOutput, error) {
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		jwks, err := in.Body.jwks()
		if err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{OrgID: in.OrgID, ServiceAccountID: in.ID})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		i := slices.IndexFunc(list, func(t iam.Token) bool { return t.ID == in.TokenID && t.OAuthClientID != "" })
		if i < 0 {
			return nil, errNotFound("resource")
		}
		plain, t, err := h.o.IAM.RotateAgentClient(ctx, p, list[i], jwks)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		ti := tokenInfo(t)
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "token.client_rotated", TargetType: "token", TargetID: itoa(t.ID),
			Details: map[string]any{"service_account_id": in.ID, "oauth_client_id": ti.OAuthClientID, "client_auth": ti.ClientAuth}})
		return &CreatedTokenOutput{Body: createdToken(t, plain)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateServiceAccountToken", Method: http.MethodPatch, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}",
		Summary: "Change the MCP restrictions of a service token", Tags: []string{"service-accounts"},
		Description: "Replaces the token's restrictions (toolsets, denied data classes, write mode, longest period, request limits); " +
			"they only narrow its scopes over MCP. An agent account's token without a write mode gets propose. Session only, step-up.",
	}, string(authz.ServiceAccountsManage), true), func(ctx context.Context, in *UpdateServiceTokenInput) (*TokenOutput, error) {
		p, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID), authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{OrgID: in.OrgID, ServiceAccountID: in.ID})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return h.setRestrictions(ctx, p, list, in.TokenID, in.Body.Restrictions)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeServiceAccountToken", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}",
		DefaultStatus: http.StatusNoContent, Summary: "Revoke a service token", Tags: []string{"service-accounts"},
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *ServiceTokenInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.ServiceAccountsManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{OrgID: in.OrgID, ServiceAccountID: in.ID})
		if err != nil {
			return nil, iamError(ctx, err)
		}
		if !slices.ContainsFunc(list, func(t iam.Token) bool { return t.ID == in.TokenID }) {
			return nil, errNotFound("resource")
		}
		return nil, h.revokeOrgToken(ctx, in.OrgID, in.TokenID)
	})

	// Org-wide tokens.
	huma.Register(api, op(huma.Operation{
		OperationID: "listOrgTokens", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/tokens",
		Summary: "List all tokens of the organization", Tags: []string{"tokens"},
		Description: "Personal tokens of all members and service tokens (secrets are never shown).",
	}, string(authz.TokensManage), false), func(ctx context.Context, in *OrgInput) (*TokensOutput, error) {
		if _, err := h.require(ctx, authz.TokensManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		list, err := h.o.IAM.ListTokens(ctx, iam.TokenFilter{OrgID: in.OrgID})
		return tokensOut(ctx, list, err)
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeOrgToken", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/tokens/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Revoke any token of the organization", Tags: []string{"tokens"},
	}, string(authz.TokensManage), false), func(ctx context.Context, in *OrgObjectInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.TokensManage, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		return nil, h.revokeOrgToken(ctx, in.OrgID, in.ID)
	})

	// Policies.
	huma.Register(api, op(huma.Operation{
		OperationID: "getPolicies", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/policies",
		Summary: "Get the organization's security policies", Tags: []string{"policies"},
		Description: "Readable by every member (e.g. to explain an MFA requirement).",
	}, string(authz.OrgRead), false), func(ctx context.Context, in *OrgInput) (*PolicyOutput, error) {
		if _, err := h.require(ctx, authz.OrgRead, org(in.OrgID)); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		pol, err := h.o.IAM.Policy(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		return &PolicyOutput{Body: policyFields(pol)}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updatePolicies", Method: http.MethodPut, Path: "/api/v1/orgs/{org_id}/policies",
		Summary: "Change the organization's security policies", Tags: []string{"policies"},
		Description: "Owner only, session only, step-up. Changes apply to every member's next request, tokens included.",
	}, string(authz.SecurityManage), true), func(ctx context.Context, in *UpdatePolicyInput) (*PolicyOutput, error) {
		p, err := h.require(ctx, authz.SecurityManage, org(in.OrgID))
		if err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		b := in.Body
		pol := authz.OrgPolicy{MFARequired: b.MFARequired, SessionIdleMinutes: b.SessionIdleMinutes, SessionMaxHours: b.SessionMaxHours,
			TokenMaxDays: b.TokenMaxDays, AllowNonExpiringTokens: b.AllowNonExpiringTokens, MCPEnabled: b.MCPEnabled}
		for _, c := range b.MCPScopeCeiling {
			pol.MCPScopeCeiling = append(pol.MCPScopeCeiling, authz.Permission(c))
		}
		pol.MCPDenyClasses = b.MCPDenyClasses
		if b.MCPScopeCeiling == nil || b.MCPDenyClasses == nil { // omitted: unchanged
			cur, err := h.o.IAM.Policy(ctx, in.OrgID)
			if err != nil {
				return nil, iamError(ctx, err)
			}
			if b.MCPScopeCeiling == nil {
				pol.MCPScopeCeiling = cur.MCPScopeCeiling
			}
			if b.MCPDenyClasses == nil {
				pol.MCPDenyClasses = cur.MCPDenyClasses
			}
		}
		if err := h.o.IAM.UpdatePolicy(ctx, p, in.OrgID, pol); err != nil {
			return nil, iamError(ctx, err)
		}
		saved, err := h.o.IAM.Policy(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := policyFields(saved)
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "policy.changed", Details: map[string]any{"policy": out}})
		return &PolicyOutput{Body: out}, nil
	})
}

// ownerStepUp returns the flags for granting role: making someone owner, by promotion or invitation, needs a session
// with step-up, so a leaked token cannot plant an owner that outlives its revocation.
func ownerStepUp(role authz.OrgRole) []authz.Flag {
	if role == authz.RoleOwner {
		return []authz.Flag{authz.Sensitive}
	}
	return nil
}

// memberTarget authorizes members:manage in org and loads the target membership. Owner changes, promotions to
// owner and changes to one's own membership need step-up (§3.2).
func (h *handlers) memberTarget(ctx context.Context, orgID uint32, userID int64, toOwner bool) (authz.Principal, authz.Membership, error) {
	p, err := h.require(ctx, authz.MembersManage, authz.Org(orgID))
	if err != nil {
		return p, authz.Membership{}, err
	}
	if err := h.needIAM(); err != nil {
		return p, authz.Membership{}, err
	}
	m, err := h.o.IAM.Membership(ctx, orgID, userID)
	if err != nil {
		return p, m, iamError(ctx, err)
	}
	if m.Role == authz.RoleOwner || toOwner || userID == p.UserID {
		if _, err := h.require(ctx, authz.MembersManage, authz.Org(orgID), authz.Sensitive); err != nil {
			return p, m, err
		}
	}
	return p, m, nil
}

// orgSite requires siteID to be a site of orgID (404 otherwise).
func (h *handlers) orgSite(ctx context.Context, orgID, siteID uint32) error {
	list, err := h.o.Sites.SitesByIDs(ctx, []uint32{siteID})
	if err != nil {
		slog.ErrorContext(ctx, "load site", "err", err)
		return huma.Error500InternalServerError("could not load site")
	}
	if len(list) == 0 || list[0].OrgID != orgID {
		return errNotFound("site")
	}
	return nil
}

// invite creates invitation in as inviter p (createInvitation, and an approved invite_member): its sites must be the
// org's, 50 per org per day. With SMTP adnek emails the link (an invitation whose email never left is not kept); without
// it url is the link to pass on, unless emailOnly, which refuses then (invite_member: the client never gets a link).
// more is added to the invitation.created audit details.
func (h *handlers) invite(ctx context.Context, p authz.Principal, in iam.NewInvitation, emailOnly bool, more map[string]any) (iam.Invitation, string, error) {
	for _, g := range in.SiteGrants {
		if err := h.orgSite(ctx, in.OrgID, g.SiteID); err != nil {
			return iam.Invitation{}, "", err
		}
	}
	now, key := time.Now(), itoa(int64(in.OrgID))
	if ra, b := h.invites.Blocked(key, now); b {
		return iam.Invitation{}, "", rateLimited(ra)
	}
	in.Delivery = "link"
	if mail.Enabled(h.o.Mail) {
		in.Delivery = "email"
	} else if emailOnly {
		return iam.Invitation{}, "", huma.Error503ServiceUnavailable("this server sends no email, so adnek cannot send the invitation; " +
			"invite the person in Settings › Members")
	}
	tok, inv, err := h.o.IAM.Invite(ctx, p, in)
	if err != nil {
		return iam.Invitation{}, "", iamError(ctx, err)
	}
	h.invites.Add(key, now)
	url := h.link("/invite", tok)
	if in.Delivery == "email" {
		if err := h.mailInvite(ctx, p, inv, url); err != nil {
			// SEC-08: an invitation whose email never left is not kept (no orphan to resend as a link).
			if rerr := h.o.IAM.RevokeInvitation(context.WithoutCancel(ctx), in.OrgID, inv.ID); rerr != nil {
				slog.ErrorContext(ctx, "revoke undelivered invitation", "err", rerr)
			}
			return iam.Invitation{}, "", huma.Error503ServiceUnavailable("the invitation email could not be sent and nothing was saved; try again later")
		}
		url = ""
	}
	d := map[string]any{"email": inv.Email, "role": inv.Role, "delivery": in.Delivery}
	for k, v := range more {
		d[k] = v
	}
	h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "invitation.created", TargetType: "invitation", TargetID: itoa(inv.ID), Details: d})
	return inv, url, nil
}

// mailInvite emails an invitation link in the inviter's name; failures are audited as mail.failed.
func (h *handlers) mailInvite(ctx context.Context, p authz.Principal, inv iam.Invitation, url string) error {
	inviter, lang := "", ""
	if u, err := h.o.IAM.User(ctx, p.UserID); err == nil {
		inviter, lang = u.Name, u.Locale
		if inviter == "" {
			inviter = u.Email
		}
	}
	err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.Invite(inv.Email, h.orgName(ctx, inv.OrgID), inviter, string(inv.Role), url, inv.ExpiresAt, lang))
	if err != nil {
		h.mailFailed(ctx, err)
	}
	return err
}

func (h *handlers) revokeOrgToken(ctx context.Context, orgID uint32, id int64) error {
	if err := h.o.IAM.RevokeToken(ctx, orgID, id); err != nil {
		return iamError(ctx, err)
	}
	h.audit(ctx, audit.Event{OrgID: orgID, Action: "token.revoked", TargetType: "token", TargetID: itoa(id)})
	return nil
}

func (h *handlers) orgName(ctx context.Context, orgID uint32) string {
	if h.o.Names == nil {
		return ""
	}
	name, err := h.o.Names.OrgName(ctx, orgID)
	if err != nil {
		return ""
	}
	return name
}

// notifyOwners emails every owner of org (owner changes, §3.2); without SMTP the audit event is the notice.
func (h *handlers) notifyOwners(ctx context.Context, orgID uint32, what mail.Notice) {
	if !mail.Enabled(h.o.Mail) {
		return
	}
	members, err := h.o.IAM.Members(ctx, orgID)
	if err != nil {
		return
	}
	for _, m := range members {
		if m.Role == authz.RoleOwner {
			lang := ""
			if u, err := h.o.IAM.User(ctx, m.User.ID); err == nil {
				lang = u.Locale
			}
			if err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.SecurityNotice(m.User.Email, what, lang)); err != nil {
				h.mailFailed(ctx, err)
			}
		}
	}
}

// Request and response bodies of the org endpoints.
type (
	RoleInfo struct {
		ID              string   `json:"id"`
		Level           string   `json:"level" enum:"org,site"`
		Description     string   `json:"description"`
		Permissions     []string `json:"permissions" nullable:"false"`
		VisitorDataAdds []string `json:"visitor_data_adds" nullable:"false" doc:"Permissions the visitor data add-on adds"`
	}
	RolesOutput struct {
		Body struct {
			Roles []RoleInfo `json:"roles" nullable:"false"`
		}
	}
	MembersOutput struct {
		Body struct {
			Members []MemberInfo `json:"members" nullable:"false"`
		}
	}
	UpdateMemberInput struct {
		OrgID  uint32 `path:"org_id"`
		UserID int64  `path:"user_id"`
		Body   struct {
			Role        *string `json:"role,omitempty" enum:"owner,admin,analyst,viewer,member,billing"`
			VisitorData *bool   `json:"visitor_data,omitempty"`
			Disabled    *bool   `json:"disabled,omitempty" doc:"true disables the person's account (sign-in, sessions, tokens, connected apps); false re-enables it"`
		}
	}
	RemoveMemberInput struct {
		OrgID      uint32 `path:"org_id"`
		UserID     int64  `path:"user_id"`
		ReassignTo int64  `query:"reassign_to" doc:"Reassign the member's service accounts to this member instead of disabling them"`
	}
	RemovalOutput struct {
		Body struct {
			TokensRevoked         int64      `json:"tokens_revoked"`
			InvitationsRevoked    int64      `json:"invitations_revoked"`
			ServiceAccounts       []int64    `json:"service_accounts" nullable:"false"`
			ServiceAccountsAction string     `json:"service_accounts_action" enum:"disabled,reassigned"`
			UnsupervisedAgents    []AgentRef `json:"unsupervised_agents" nullable:"false" doc:"Agents the member supervised, now suspended until an owner or admin assigns a new supervisor"`
		}
	}
	SiteGrantRef struct {
		OrgID  uint32 `path:"org_id"`
		UserID int64  `path:"user_id"`
		SiteID uint32 `path:"site_id"`
	}
	SiteGrantInput struct {
		OrgID  uint32 `path:"org_id"`
		UserID int64  `path:"user_id"`
		SiteID uint32 `path:"site_id"`
		Body   struct {
			Role        string `json:"role" enum:"site_admin,analyst,viewer"`
			VisitorData bool   `json:"visitor_data,omitempty"`
		}
	}
	OrgObjectInput struct {
		OrgID uint32 `path:"org_id"`
		ID    int64  `path:"id"`
	}
	InvitationsOutput struct {
		Body struct {
			Invitations []InvitationInfo `json:"invitations" nullable:"false"`
		}
	}
	CreateInvitationInput struct {
		OrgID uint32 `path:"org_id"`
		Body  struct {
			Email         string                 `json:"email" maxLength:"254"`
			Role          string                 `json:"role" enum:"owner,admin,analyst,viewer,member,billing"`
			VisitorData   bool                   `json:"visitor_data,omitempty"`
			SiteGrants    []iam.InvitedSiteGrant `json:"site_grants,omitempty"`
			ExpiresInDays int                    `json:"expires_in_days,omitempty" minimum:"0" maximum:"30" doc:"Default 7"`
		}
	}
	CreatedInvitationOutput struct {
		Body struct {
			Invitation InvitationInfo `json:"invitation"`
			InviteURL  string         `json:"invite_url,omitempty" doc:"Without SMTP: the link to pass on (shown once)"`
		}
	}
	ResendInvitationInput struct {
		OrgID uint32 `path:"org_id"`
		ID    int64  `path:"id"`
		Body  *struct {
			Delivery string `json:"delivery,omitempty" enum:"email,link" doc:"Default: email with SMTP, else link"`
		}
	}
	InvitationTokenInput struct {
		Token string `path:"token"`
	}
	InvitationPreviewOutput struct {
		Body struct {
			OrgName       string    `json:"org_name"`
			Email         string    `json:"email"`
			Role          string    `json:"role"`
			ExpiresAt     time.Time `json:"expires_at"`
			AccountExists bool      `json:"account_exists" doc:"Sign in to accept; otherwise create the account while accepting"`
		}
	}
	AcceptInvitationInput struct {
		Token string `path:"token"`
		Body  struct {
			Name     string `json:"name,omitempty" maxLength:"200"`
			Password string `json:"password,omitempty" maxLength:"256" doc:"New accounts only (15 characters or more)"`
		}
	}
	AcceptOutput struct {
		SetCookie string `header:"Set-Cookie"`
		Body      struct {
			OrgID uint32 `json:"org_id"`
		}
	}
	ServiceAccountsOutput struct {
		Body struct {
			ServiceAccounts []ServiceAccountInfo `json:"service_accounts" nullable:"false"`
		}
	}
	ServiceAccountOutput struct {
		Body ServiceAccountInfo
	}
	CreateServiceAccountInput struct {
		OrgID uint32 `path:"org_id"`
		Body  struct {
			Name        string `json:"name" minLength:"1" maxLength:"100"`
			Description string `json:"description,omitempty" maxLength:"500"`
			Kind        string `json:"kind,omitempty" enum:"integration,agent,ci" default:"integration"`
			Role        string `json:"role" enum:"admin,analyst,viewer,member" doc:"Agents: analyst, viewer or member"`
			VisitorData bool   `json:"visitor_data,omitempty"`
			// Agents only.
			Group            string   `json:"group,omitempty" maxLength:"50" doc:"Agents: group label, e.g. paperclip, so an agent group is visible and revocable as a unit"`
			SupervisorUserID int64    `json:"supervisor_user_id,omitempty" doc:"Agents (required): a member whose own role covers the agent's"`
			AllowedCIDRs     []string `json:"allowed_cidrs,omitempty" maxItems:"20" doc:"Agents: its tokens work only from these networks, e.g. 203.0.113.0/24"`
		}
	}
	UpdateServiceAccountInput struct {
		OrgID uint32 `path:"org_id"`
		ID    int64  `path:"id"`
		Body  struct {
			Name        *string `json:"name,omitempty" minLength:"1" maxLength:"100"`
			Description *string `json:"description,omitempty" maxLength:"500"`
			Role        *string `json:"role,omitempty" enum:"admin,analyst,viewer,member"`
			VisitorData *bool   `json:"visitor_data,omitempty"`
			Disabled    *bool   `json:"disabled,omitempty"`
			// Agents only; step-up.
			Group            *string  `json:"group,omitempty" maxLength:"50" doc:"Agents: group label; empty for none"`
			SupervisorUserID *int64   `json:"supervisor_user_id,omitempty" doc:"Agents: a member whose own role covers the agent's"`
			AllowedCIDRs     []string `json:"allowed_cidrs,omitempty" maxItems:"20" doc:"Agents: its tokens work only from these networks; an empty list allows any network"`
		}
	}
	CreateServiceTokenInput struct {
		OrgID uint32 `path:"org_id"`
		ID    int64  `path:"id"`
		Body  struct {
			NewTokenFields
			NeverExpires bool               `json:"never_expires,omitempty" doc:"Only if the organization allows non-expiring tokens"`
			OAuthClient  *OAuthClientFields `json:"oauth_client,omitempty" doc:"Agents: create an OAuth client for grant_type client_credentials instead of a bearer token"`
		}
	}
	RotateClientInput struct {
		OrgID   uint32 `path:"org_id"`
		ID      int64  `path:"id"`
		TokenID int64  `path:"token_id"`
		Body    OAuthClientFields
	}
	ServiceTokenInput struct {
		OrgID   uint32 `path:"org_id"`
		ID      int64  `path:"id"`
		TokenID int64  `path:"token_id"`
	}
	UpdateServiceTokenInput struct {
		OrgID   uint32 `path:"org_id"`
		ID      int64  `path:"id"`
		TokenID int64  `path:"token_id"`
		Body    RestrictionsBody
	}
	PolicyOutput struct {
		Body PolicyFields
	}
	UpdatePolicyInput struct {
		OrgID uint32 `path:"org_id"`
		Body  PolicyFields
	}
)

// ownerChanged is the owners' notice when an owner was disabled or enabled (action member.disabled/enabled).
func ownerChanged(action string) mail.Notice {
	if action == "member.enabled" {
		return mail.Notice{EN: "An owner of an adnek organisation you own was enabled.",
			DE: "Ein Inhaber einer eigenen adnek-Organisation wurde aktiviert."}
	}
	return mail.Notice{EN: "An owner of an adnek organisation you own was disabled.",
		DE: "Ein Inhaber einer eigenen adnek-Organisation wurde deaktiviert."}
}
