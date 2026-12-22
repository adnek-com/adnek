package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
)

// Org members: roles, status, site grants (registerOrgs registers them in order).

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

func registerMembers(api huma.API, h *handlers) {
	org := func(id uint32) authz.Resource { return authz.Org(id) }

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
