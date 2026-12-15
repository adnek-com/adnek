package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// asMetadata is the RFC 8414 document (§7.2). Own struct: oauthex.AuthServerMeta always emits jwks_uri.
type asMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RevocationEndpoint                string   `json:"revocation_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint,omitempty"`
	ResponseTypesSupported            []string `json:"response_types_supported"`
	GrantTypesSupported               []string `json:"grant_types_supported"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
	TokenEndpointAuthSigningAlgs      []string `json:"token_endpoint_auth_signing_alg_values_supported"`
	GrantProfilesSupported            []string `json:"authorization_grant_profiles_supported,omitempty"`
	RevocationAuthMethodsSupported    []string `json:"revocation_endpoint_auth_methods_supported"`
	ScopesSupported                   []string `json:"scopes_supported"`
	AuthorizationResponseIss          bool     `json:"authorization_response_iss_parameter_supported"`
	ClientIDMetadataDocumentSupported bool     `json:"client_id_metadata_document_supported"`
}

// ScopesSupported are the OAuth-grantable scopes (§3.3 rule 3), in the order of §7.2.
var ScopesSupported = []authz.Permission{authz.OrgRead, authz.SitesRead, authz.StatsRead, authz.VisitsRead, authz.ConfigWrite,
	authz.GoalsWrite, authz.FunnelsWrite, authz.SegmentsWrite, authz.DashboardsWrite, authz.AnnotationsWrite}

func (s *Server) handleASMetadata(w http.ResponseWriter, _ *http.Request) {
	m := asMetadata{
		Issuer: s.issuer, AuthorizationEndpoint: s.issuer + "/oauth/authorize", TokenEndpoint: s.issuer + "/oauth/token",
		RevocationEndpoint: s.issuer + "/oauth/revoke", ResponseTypesSupported: []string{"code"},
		GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
		CodeChallengeMethodsSupported:     []string{"S256"},
		TokenEndpointAuthMethodsSupported: []string{"none", "private_key_jwt"}, // private_key_jwt: metadata documents with jwks
		RevocationAuthMethodsSupported:    []string{"none", "private_key_jwt"},
		AuthorizationResponseIss:          true, ClientIDMetadataDocumentSupported: true,
	}
	for _, a := range iam.ClientAlgs {
		m.TokenEndpointAuthSigningAlgs = append(m.TokenEndpointAuthSigningAlgs, string(a))
	}
	if s.agentTokenSupported() { // agents' OAuth clients: private_key_jwt or a client secret (MCP client credentials extension)
		m.GrantTypesSupported = append(m.GrantTypesSupported, GrantClientCredentials)
		m.TokenEndpointAuthMethodsSupported = append(m.TokenEndpointAuthMethodsSupported, "client_secret_basic", "client_secret_post")
	}
	if s.d.IDJAG != nil { // Enterprise-Managed Authorization; which IdPs are trusted is never disclosed (spec §5)
		m.GrantTypesSupported = append(m.GrantTypesSupported, GrantJWTBearer)
		m.GrantProfilesSupported = []string{"urn:ietf:params:oauth:grant-profile:id-jag"}
	}
	if s.cfg.DCR {
		m.RegistrationEndpoint = s.issuer + "/oauth/register"
	}
	for _, p := range ScopesSupported {
		m.ScopesSupported = append(m.ScopesSupported, string(p))
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m)
}

// prmHandler serves the RFC 9728 document of resource with the SDK handler (Mount adds CORS). scopes_supported is
// minimal on purpose (§7.2): more is requested by step-up.
func (s *Server) prmHandler(resource string) http.Handler {
	return auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource: resource, AuthorizationServers: []string{s.issuer}, ScopesSupported: []string{string(DefaultScope)},
		BearerMethodsSupported: []string{"header"}, ResourceName: s.cfg.ResourceName,
	})
}

// MetadataURL returns the protected resource metadata URL of a canonical resource (path-inserted form).
func (s *Server) MetadataURL(resource string) string {
	return s.issuer + "/.well-known/oauth-protected-resource" + strings.TrimPrefix(resource, s.issuer)
}

// UnauthorizedChallenge is the WWW-Authenticate value of a 401 on resource (§7.2): resource_metadata and the
// default scope; invalidToken adds error="invalid_token" (a token was sent but is unknown, expired, revoked or
// for another audience).
func (s *Server) UnauthorizedChallenge(resource string, invalidToken bool) string {
	v := `Bearer resource_metadata="` + s.MetadataURL(resource) + `", scope="` + string(DefaultScope) + `"`
	if invalidToken {
		v = `Bearer error="invalid_token", ` + strings.TrimPrefix(v, "Bearer ")
	}
	return v
}

// InsufficientScopeChallenge is the WWW-Authenticate value of a 403 insufficient_scope (RFC 6750 §3.1, §7.6):
// every scope the operation needs, in one challenge.
func (s *Server) InsufficientScopeChallenge(resource string, required []authz.Permission) string {
	sc := make([]string, 0, len(required))
	for _, p := range required {
		if !slices.Contains(sc, string(p)) {
			sc = append(sc, string(p))
		}
	}
	return `Bearer error="insufficient_scope", scope="` + strings.Join(sc, " ") + `", resource_metadata="` +
		s.MetadataURL(resource) + `"`
}

// VerifyToken resolves an adko_ access token for the canonical resource it was sent to (MCPResource or
// APIResource) to a principal with Cred.Type oauth, or an agent's client-credentials token to the agent's principal
// (Cred.Type service_token, as its adks_ tokens; iam.ErrAgentUnsupervised and iam.ErrNetworkNotAllowed as there). Malformed, unknown, expired and revoked tokens, tokens for
// another audience, removed members, disabled users and orgs with MCP turned off are iam.ErrUnauthenticated
// (401); other errors are store failures (500, never 401).
func (s *Server) VerifyToken(ctx context.Context, plaintext, resource string) (authz.Principal, error) {
	if isAgentToken(plaintext) { // an agent's client-credentials token (agent.go); ctx carries the client address
		return s.verifyAgentToken(ctx, plaintext, resource)
	}
	if p, ok := iam.ParseToken(plaintext); !ok || p != PrefixAccess {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	t, g, err := s.d.Store.OAuthToken(ctx, sha(plaintext))
	if errors.Is(err, iam.ErrNotFound) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, err
	}
	if t.Kind != KindAccess || !s.now().Before(t.ExpiresAt) || g.Resource != resource {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	return s.grantPrincipal(ctx, g)
}

// GrantPrincipal is the current principal of grant id of org, as VerifyToken resolves its access tokens: an approved
// MCP change runs with the rights its requester has now (MCP concept §6.7). Ended or revoked grants, removed members
// and orgs with MCP turned off are iam.ErrUnauthenticated.
func (s *Server) GrantPrincipal(ctx context.Context, orgID uint32, id int64) (authz.Principal, error) {
	g, err := s.d.Store.OAuthGrant(ctx, orgID, id)
	if errors.Is(err, iam.ErrNotFound) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, err
	}
	return s.grantPrincipal(ctx, g)
}

func (s *Server) grantPrincipal(ctx context.Context, g Grant) (authz.Principal, error) {
	if g.RevokedAt != nil || !s.now().Before(g.ExpiresAt) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	u, err := s.d.Store.UserByID(ctx, g.UserID)
	if errors.Is(err, iam.ErrNotFound) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	if err != nil {
		return authz.Principal{}, err
	}
	grants, pols, err := s.d.Store.UserGrants(ctx, g.UserID)
	if err != nil {
		return authz.Principal{}, err
	}
	if _, member := grants.Orgs[g.OrgID]; !member || u.Status != "active" || !pols[g.OrgID].MCPEnabled {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	if err := s.d.Store.TouchOAuthGrant(authz.WithTenant(ctx, g.OrgID), g.ID); err != nil { // RLS: the grant's org
		return authz.Principal{}, err
	}
	aal := uint8(1)
	if u.HasSecondFactor() {
		aal = 2
	}
	scopes := slices.Clone(g.Scopes)
	if scopes == nil {
		scopes = []authz.Permission{} // never nil: nil means "session" to authz
	}
	return authz.Principal{
		Kind: authz.KindUser, UserID: g.UserID, OrgID: g.OrgID, AuthMethod: "token", AAL: aal,
		Cred: authz.Credential{Type: authz.CredOAuth, ID: g.ID, Scopes: scopes, SiteIDs: g.SiteIDs, ClientID: g.ClientID, Resource: g.Resource,
			Restrictions: g.Restrictions},
		Grants: grants, Policies: pols,
	}, nil
}
