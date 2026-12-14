package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/oauth"
)

// OAuthGrantStore lists and revokes the caller's OAuth grants (Account → Connected apps).
type OAuthGrantStore interface {
	ListUserOAuthGrants(ctx context.Context, userID int64) ([]oauth.UserGrant, error)
	RevokeUserOAuthGrant(ctx context.Context, userID, id int64) error
	SetUserOAuthGrantRestrictions(ctx context.Context, userID, id int64, r authz.Restrictions) error
	// Org-wide (Settings › AI access, tokens:manage).
	ListOrgOAuthGrants(ctx context.Context, orgID uint32) ([]oauth.UserGrant, error)
	RevokeOrgOAuthGrant(ctx context.Context, orgID uint32, id int64) error
	RevokeOrgOAuthGrants(ctx context.Context, orgID uint32, resource string) (int64, error) // grants for resource only
}

// OAuthGrant is an app connected to the caller's account through OAuth (MCP clients, third-party apps).
type OAuthGrant struct {
	ID           int64              `json:"id"`
	OrgID        uint32             `json:"org_id"`
	OrgName      string             `json:"org_name"`
	ClientID     string             `json:"client_id"`
	ClientName   string             `json:"client_name"`
	ClientHost   string             `json:"client_host" doc:"Host of the client metadata document; empty for dynamically registered (unverified) clients"`
	Registration string             `json:"registration" enum:"cimd,dcr,preregistered"`
	LogoURI      string             `json:"logo_uri,omitempty"`
	Resource     string             `json:"resource" doc:"What the app can call: {base}/mcp or {base}/api/v1"`
	Scopes       []string           `json:"scopes" nullable:"false"`
	SiteIDs      []uint32           `json:"site_ids" doc:"null = all sites you can access"`
	CreatedAt    time.Time          `json:"created_at"`
	LastUsedAt   *time.Time         `json:"last_used_at"`
	ExpiresAt    time.Time          `json:"expires_at" doc:"End of the connection unless renewed by signing in again"`
	Restrictions authz.Restrictions `json:"restrictions" doc:"What the app may do over MCP, on top of its scopes; write_mode empty = direct"`
	// Org-wide lists only: who connected the app.
	UserID    int64  `json:"user_id,omitempty"`
	UserEmail string `json:"user_email,omitempty"`
	UserName  string `json:"user_name,omitempty"`
}

func grantInfo(g oauth.UserGrant) OAuthGrant {
	og := OAuthGrant{ID: g.ID, OrgID: g.OrgID, OrgName: g.OrgName, ClientID: g.ClientID, ClientName: g.ClientName,
		Registration: g.Registration, LogoURI: g.LogoURI, Resource: g.Resource, Scopes: []string{}, SiteIDs: g.SiteIDs,
		CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt, ExpiresAt: g.ExpiresAt, Restrictions: g.Restrictions,
		UserID: g.UserID, UserEmail: g.UserEmail, UserName: g.UserName}
	if g.Registration == oauth.RegCIMD {
		if u, err := url.Parse(g.ClientID); err == nil {
			og.ClientHost = u.Hostname()
		}
	}
	for _, s := range g.Scopes {
		og.Scopes = append(og.Scopes, string(s))
	}
	return og
}

// RevokeAllOutput is the response of revokeAllAIAccess.
type RevokeAllOutput struct {
	Body struct {
		GrantsRevoked int64 `json:"grants_revoked" doc:"OAuth connections to the MCP endpoint revoked"`
		TokensRevoked int64 `json:"tokens_revoked" doc:"Agent tokens revoked"`
	}
}

// OAuthGrantsOutput is the response of listMyOAuthGrants.
type OAuthGrantsOutput struct {
	Body struct {
		Grants []OAuthGrant `json:"grants" nullable:"false"`
	}
}

func registerOAuthGrants(api huma.API, h *handlers) {
	tags := []string{"account"}
	huma.Register(api, op(huma.Operation{
		OperationID: "listMyOAuthGrants", Method: http.MethodGet, Path: "/api/v1/me/oauth-grants",
		Summary: "List your connected apps", Tags: tags,
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*OAuthGrantsOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if h.o.OAuthGrants == nil {
			return nil, huma.Error503ServiceUnavailable("OAuth is not configured")
		}
		list, err := h.o.OAuthGrants.ListUserOAuthGrants(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &OAuthGrantsOutput{}
		out.Body.Grants = make([]OAuthGrant, len(list))
		for i, g := range list {
			out.Body.Grants[i] = grantInfo(g)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMyOAuthGrant", Method: http.MethodPatch, Path: "/api/v1/me/oauth-grants/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Change what a connected app may do over MCP", Tags: tags,
		Description: "Replaces the grant's restrictions (toolsets, denied data classes, write mode, longest period, request limits); " +
			"they only narrow its scopes and apply from the app's next request. Session only, step-up (loosening them widens " +
			"what the app may do).",
	}, permAccount, true), func(ctx context.Context, in *UpdateMyTokenInput) (*struct{}, error) {
		p, _, err := account(ctx, authz.Sensitive)
		if err != nil {
			return nil, err
		}
		if h.o.OAuthGrants == nil {
			return nil, huma.Error503ServiceUnavailable("OAuth is not configured")
		}
		r := in.Body.Restrictions
		if err := r.Validate(); err != nil {
			return nil, huma.Error422UnprocessableEntity(err.Error())
		}
		list, err := h.o.OAuthGrants.ListUserOAuthGrants(ctx, p.UserID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		i := slices.IndexFunc(list, func(g oauth.UserGrant) bool { return g.ID == in.ID })
		if i < 0 {
			return nil, errNotFound("resource")
		}
		if err := h.o.OAuthGrants.SetUserOAuthGrantRestrictions(ctx, p.UserID, in.ID, r); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: list[i].OrgID, Action: "oauth.restrictions_changed", TargetType: "oauth_grant", TargetID: itoa(in.ID),
			Details: map[string]any{"restrictions": r}})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeMyOAuthGrant", Method: http.MethodDelete, Path: "/api/v1/me/oauth-grants/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Disconnect an app", Description: "Revokes the grant and all its tokens; effective on the app's next request.", Tags: tags,
	}, permAccount, true), func(ctx context.Context, in *IDInput) (*struct{}, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if h.o.OAuthGrants == nil {
			return nil, huma.Error503ServiceUnavailable("OAuth is not configured")
		}
		if err := h.o.OAuthGrants.RevokeUserOAuthGrant(ctx, p.UserID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "oauth.revoked", TargetType: "oauth_grant", TargetID: itoa(in.ID),
			Details: map[string]any{"by": "user"}})
		return nil, nil
	})

	// Org-wide: Settings › AI access (MCP concept §6.8).
	huma.Register(api, op(huma.Operation{
		OperationID: "listOrgOAuthGrants", Method: http.MethodGet, Path: "/api/v1/orgs/{org_id}/oauth-grants",
		Summary: "List the organization's connected apps", Tags: []string{"tokens"},
		Description: "Active OAuth connections (MCP clients, third-party apps) of every member, with who connected them.",
	}, string(authz.TokensManage), false), func(ctx context.Context, in *OrgInput) (*OAuthGrantsOutput, error) {
		if _, err := h.require(ctx, authz.TokensManage, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if h.o.OAuthGrants == nil {
			return nil, huma.Error503ServiceUnavailable("OAuth is not configured")
		}
		list, err := h.o.OAuthGrants.ListOrgOAuthGrants(ctx, in.OrgID)
		if err != nil {
			return nil, iamError(ctx, err)
		}
		out := &OAuthGrantsOutput{}
		out.Body.Grants = make([]OAuthGrant, len(list))
		for i, g := range list {
			out.Body.Grants[i] = grantInfo(g)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeOrgOAuthGrant", Method: http.MethodDelete, Path: "/api/v1/orgs/{org_id}/oauth-grants/{id}",
		DefaultStatus: http.StatusNoContent, Summary: "Disconnect any app of the organization", Tags: []string{"tokens"},
		Description: "Revokes the grant and all its tokens; effective on the app's next request.",
	}, string(authz.TokensManage), false), func(ctx context.Context, in *OrgObjectInput) (*struct{}, error) {
		if _, err := h.require(ctx, authz.TokensManage, authz.Org(in.OrgID)); err != nil {
			return nil, err
		}
		if h.o.OAuthGrants == nil {
			return nil, huma.Error503ServiceUnavailable("OAuth is not configured")
		}
		if err := h.o.OAuthGrants.RevokeOrgOAuthGrant(ctx, in.OrgID, in.ID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "oauth.revoked", TargetType: "oauth_grant", TargetID: itoa(in.ID),
			Details: map[string]any{"by": "admin"}})
		return nil, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "revokeAllAIAccess", Method: http.MethodPost, Path: "/api/v1/orgs/{org_id}/ai-access/revoke-all",
		Summary: "Revoke all AI access", Tags: []string{"tokens"},
		Description: "Revokes every OAuth connection of the organization to the MCP endpoint and every token of its agent " +
			"service accounts, effective on their next request. The agents themselves stay (new tokens can be created). " +
			"OAuth connections to the REST API, personal tokens and other service tokens stay too, also those with MCP " +
			"restrictions; revoke them one by one. Needs tokens:manage and service_accounts:manage. Session only, step-up.",
	}, string(authz.TokensManage), true), func(ctx context.Context, in *OrgInput) (*RevokeAllOutput, error) {
		if _, err := h.require(ctx, authz.ServiceAccountsManage, authz.Org(in.OrgID), authz.Sensitive); err != nil {
			return nil, err
		}
		if _, err := h.require(ctx, authz.TokensManage, authz.Org(in.OrgID), authz.Sensitive); err != nil {
			return nil, err
		}
		if err := h.needIAM(); err != nil {
			return nil, err
		}
		out := &RevokeAllOutput{}
		var err error
		if h.o.OAuthGrants != nil {
			mcp := strings.TrimRight(h.o.BaseURL, "/") + "/mcp" // the canonical resource of /mcp (oauth.Server.MCPResource)
			if h.o.Auth != nil && h.o.Auth.OAuth != nil {
				mcp = h.o.Auth.OAuth.MCPResource()
			}
			if out.Body.GrantsRevoked, err = h.o.OAuthGrants.RevokeOrgOAuthGrants(ctx, in.OrgID, mcp); err != nil {
				return nil, iamError(ctx, err)
			}
		}
		if out.Body.TokensRevoked, err = h.o.IAM.RevokeAgentTokens(ctx, in.OrgID); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{OrgID: in.OrgID, Action: "ai_access.revoked_all",
			Details: map[string]any{"grants_revoked": out.Body.GrantsRevoked, "tokens_revoked": out.Body.TokensRevoked}})
		return out, nil
	})
}
