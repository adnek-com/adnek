package api

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// Service accounts and their tokens (registerOrgs registers them in order).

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

func registerServiceAccounts(api huma.API, h *handlers) {
	org := func(id uint32) authz.Resource { return authz.Org(id) }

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
		Description: "Changing role, granting visitor_data or enabling a disabled account needs a session with step-up, as " +
			"creating the account does. " +
			"Agents: group, supervisor_user_id and allowed_cidrs (an empty list allows any network) follow the rules of " +
			"creation. Every change of an agent needs a session with step-up, as creating one does, except only disabling " +
			"it. Assigning a supervisor to a suspended agent (unsupervised) lifts the suspension (audited as " +
			"service_account.resumed).",
	}, string(authz.ServiceAccountsManage), false), func(ctx context.Context, in *UpdateServiceAccountInput) (*ServiceAccountOutput, error) {
		b := in.Body
		agentFields := b.Group != nil || b.SupervisorUserID != nil || b.AllowedCIDRs != nil
		// Widening rights needs what creating the account needed: a role (or visitor data) handed out over a token
		// would let a leaked token quietly raise an integration account it does not own, and enabling one would
		// revive its tokens.
		enable := b.Disabled != nil && !*b.Disabled
		sensitive := agentFields || enable || b.Role != nil || (b.VisitorData != nil && *b.VisitorData)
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
}
