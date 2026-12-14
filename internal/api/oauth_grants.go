package api

import (
	"context"
	"net/http"
	"net/url"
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
			og := OAuthGrant{ID: g.ID, OrgID: g.OrgID, OrgName: g.OrgName, ClientID: g.ClientID, ClientName: g.ClientName,
				Registration: g.Registration, LogoURI: g.LogoURI, Resource: g.Resource, Scopes: []string{}, SiteIDs: g.SiteIDs,
				CreatedAt: g.CreatedAt, LastUsedAt: g.LastUsedAt, ExpiresAt: g.ExpiresAt, Restrictions: g.Restrictions}
			if g.Registration == oauth.RegCIMD {
				if u, err := url.Parse(g.ClientID); err == nil {
					og.ClientHost = u.Hostname()
				}
			}
			for _, s := range g.Scopes {
				og.Scopes = append(og.Scopes, string(s))
			}
			out.Body.Grants[i] = og
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMyOAuthGrant", Method: http.MethodPatch, Path: "/api/v1/me/oauth-grants/{id}", DefaultStatus: http.StatusNoContent,
		Summary: "Change what a connected app may do over MCP", Tags: tags,
		Description: "Replaces the grant's restrictions (toolsets, denied data classes, write mode, longest period, request limits); " +
			"they only narrow its scopes and apply from the app's next request.",
	}, permAccount, true), func(ctx context.Context, in *UpdateMyTokenInput) (*struct{}, error) {
		p, _, err := account(ctx, authz.SessionOnly)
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
		if err := h.o.OAuthGrants.SetUserOAuthGrantRestrictions(ctx, p.UserID, in.ID, r); err != nil {
			return nil, iamError(ctx, err)
		}
		h.audit(ctx, audit.Event{Action: "oauth.restrictions_changed", TargetType: "oauth_grant", TargetID: itoa(in.ID),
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
}
