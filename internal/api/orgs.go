package api

import (
	"context"
	"log/slog"
	"net/http"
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

	registerMembers(api, h)
	registerInvitations(api, h)
	registerServiceAccounts(api, h)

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

// notifyOwners emails every owner of org (owner changes, §3.2) and returns how many mails were sent; without SMTP
// the audit event is the notice.
func (h *handlers) notifyOwners(ctx context.Context, orgID uint32, what mail.Notice) (sent int) {
	if !mail.Enabled(h.o.Mail) {
		return 0
	}
	members, err := h.o.IAM.Members(ctx, orgID)
	if err != nil {
		slog.ErrorContext(ctx, "notify owners", "org", orgID, "err", err)
		return 0
	}
	for _, m := range members {
		if m.Role == authz.RoleOwner {
			if err := h.o.Mail.Send(context.WithoutCancel(ctx), mail.SecurityNotice(m.User.Email, what, m.User.Locale)); err != nil {
				h.mailFailed(ctx, err)
			} else {
				sent++
			}
		}
	}
	return sent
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
