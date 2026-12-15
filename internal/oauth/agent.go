package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// OAuth client credentials for agents (MCP extension "OAuth Client Credentials", MCP concept §5 P4): an agent's OAuth
// client (iam client.go) gets an access token for /mcp or /mcp/readonly with grant_type client_credentials. The token is
// signed, not stored: every use resolves the client as it is now (AgentClientPrincipal), so revoking it, its expiry, a
// disabled or suspended agent, its allowed networks and a rotated credential take effect on the next call. It acts
// exactly as the agent's adks_ tokens do: same principal, role, sites, restrictions; MCP only.

// AgentTokenTTL is the lifetime of an agent's client-credentials access token.
const AgentTokenTTL = 15 * time.Minute

// GrantClientCredentials and GrantJWTBearer are the grant types beyond authorization_code and refresh_token.
const (
	GrantClientCredentials = "client_credentials"
	GrantJWTBearer         = "urn:ietf:params:oauth:grant-type:jwt-bearer" //nolint:gosec // G101 false positive: a grant type URN
)

// Agents resolves agents' OAuth clients; *iam.Service implements it.
type Agents interface {
	AgentClient(ctx context.Context, clientID string) (iam.Token, error)
	AgentClientPrincipal(ctx context.Context, orgID uint32, id int64) (authz.Principal, iam.Token, error)
}

// agentClaims are the signed contents of an agent access token.
type agentClaims struct {
	V        int      `json:"v"`
	Org      uint32   `json:"org"`
	Client   int64    `json:"cid"` // api_tokens.id of the OAuth client
	Resource string   `json:"aud"` // canonical resource (MCPResource)
	ReadOnly bool     `json:"ro,omitempty"`
	Scopes   []string `json:"sc"`
	Gen      string   `json:"gen"` // the credential it was issued with (rotation ends it)
	Iat      int64    `json:"iat"`
	Exp      int64    `json:"exp"`
	JTI      string   `json:"jti"`
}

// credentialGen identifies the credential of client t: its secret hash and keys. A rotation changes it.
func credentialGen(t iam.Token) string {
	h := sha256.New()
	h.Write([]byte(t.Hash))
	h.Write(t.ClientJWKS)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// agentTokenSupported reports whether client_credentials is offered: agents are wired and a signing key is set
// (ADNEK_SECRET_KEY).
func (s *Server) agentTokenSupported() bool { return s.d.Agents != nil && len(s.cfg.TokenKey) > 0 }

func (s *Server) tokenMAC(payload string) []byte {
	m := hmac.New(sha256.New, s.cfg.TokenKey)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// clientCredentials is grant_type client_credentials: an agent's OAuth client authenticates and gets an access token for
// the MCP resource it names (default /mcp; never /api/v1, agents are MCP only), with the scopes it asks for out of its own
// (default all of them).
func (s *Server) clientCredentials(w http.ResponseWriter, r *http.Request) {
	if !s.agentTokenSupported() {
		tokenError(w, "unsupported_grant_type", "client_credentials needs ADNEK_SECRET_KEY on this server")
		return
	}
	t, ok := s.agentClient(w, r)
	if !ok {
		return
	}
	f := r.PostForm
	res := f.Get("resource")
	readOnly := res != "" && canonical(res) == canonical(s.MCPReadOnlyResource())
	if res != "" && canonical(res) != canonical(s.mcp) && !readOnly {
		tokenError(w, "invalid_target", "agents use MCP only: resource must be "+s.mcp+" or "+s.MCPReadOnlyResource())
		return
	}
	scopes := make([]string, 0, len(t.Scopes))
	for _, p := range t.Scopes {
		scopes = append(scopes, string(p))
	}
	if sc := f.Get("scope"); sc != "" { // narrows the client's scopes, never widens them
		scopes = scopes[:0]
		for p := range strings.FieldsSeq(sc) {
			if !authz.Covers(t.Scopes, authz.Permission(p)) {
				tokenError(w, "invalid_scope", "scope "+p+" exceeds the client's scopes")
				return
			}
			scopes = append(scopes, p)
		}
	}
	ctx := iam.WithClientIP(r.Context(), s.d.ClientIP(r))
	p, cur, err := s.d.Agents.AgentClientPrincipal(ctx, t.OrgID, t.ID)
	ev := audit.Event{OrgID: t.OrgID, ActorType: audit.ActorServiceAccount, ActorID: t.ServiceAccountID, CredentialID: t.ID, OAuthClientID: t.OAuthClientID,
		Action: "oauth.client_credentials", TargetType: "token", TargetID: strconv.FormatInt(t.ID, 10),
		Details: map[string]any{"client_id": t.OAuthClientID, "resource": res, "scopes": scopes}}
	deny := func(code, desc, reason string) {
		ev.Outcome, ev.Details["reason"] = audit.Denied, reason
		s.auditAgent(ctx, r, ev)
		tokenError(w, code, desc)
	}
	switch {
	case errors.Is(err, iam.ErrAgentUnsupervised):
		deny("unauthorized_client", "this agent is suspended because it has no supervisor; an owner or admin must assign one", "agent_unsupervised")
		return
	case errors.Is(err, iam.ErrNetworkNotAllowed):
		deny("unauthorized_client", "this agent may not be used from this network", "network_not_allowed")
		return
	case errors.Is(err, iam.ErrUnauthenticated): // revoked, expired, disabled agent
		deny("invalid_client", "the client is revoked or expired, or its agent is disabled", "revoked")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	case !p.Policies[t.OrgID].MCPEnabled:
		deny("unauthorized_client", "this organization has turned MCP off", "mcp_disabled")
		return
	}
	now := s.now()
	c := agentClaims{V: 1, Org: t.OrgID, Client: t.ID, Resource: s.mcp, ReadOnly: readOnly, Scopes: scopes, Gen: credentialGen(cur),
		Iat: now.Unix(), Exp: now.Add(AgentTokenTTL).Unix(), JTI: rand.Text()}
	b, err := json.Marshal(c)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	payload := PrefixAccess + base64.RawURLEncoding.EncodeToString(b)
	at := payload + "." + base64.RawURLEncoding.EncodeToString(s.tokenMAC(payload))
	s.auditAgent(ctx, r, ev)
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, tokenResponse{AccessToken: at, TokenType: "Bearer", ExpiresIn: int(AgentTokenTTL / time.Second),
		Scope: strings.Join(scopes, " ")})
}

func (s *Server) auditAgent(ctx context.Context, r *http.Request, e audit.Event) {
	if s.d.Audit == nil {
		return
	}
	e.CredentialType, e.IP = string(authz.CredServiceToken), s.d.ClientIP(r)
	s.d.Audit.Write(ctx, e)
}

// isAgentToken reports whether tok has the form of an agent access token (signed) rather than a stored adko_ token.
func isAgentToken(tok string) bool {
	return strings.HasPrefix(tok, PrefixAccess) && strings.Contains(tok, ".")
}

// verifyAgentToken resolves an agent access token for resource: signature, expiry and audience, then the agent's client
// as it is now (iam.AgentClientPrincipal: revoked, expired, disabled, suspended, allowed networks from ctx) and the same
// credential; the principal's scopes narrow to the token's and /mcp/readonly tokens get write_mode read.
func (s *Server) verifyAgentToken(ctx context.Context, tok, resource string) (authz.Principal, error) {
	payload, sig, ok := strings.Cut(tok, ".")
	if !s.agentTokenSupported() || !ok || len(tok) > 4096 {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	mac, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(mac, s.tokenMAC(payload)) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	var c agentClaims
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(payload, PrefixAccess))
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	if c.V != 1 || c.Resource != resource || !s.now().Before(time.Unix(c.Exp, 0)) {
		return authz.Principal{}, iam.ErrUnauthenticated
	}
	p, cur, err := s.d.Agents.AgentClientPrincipal(ctx, c.Org, c.Client)
	if err != nil {
		return p, err // a suspended agent's identity, for the refusal's audit (no grants), else zero
	}
	if credentialGen(cur) != c.Gen {
		return authz.Principal{}, iam.ErrUnauthenticated // the credential was rotated since
	}
	scopes := []authz.Permission{} // never nil: nil means "session" to authz
	for _, sc := range c.Scopes {
		if authz.Covers(p.Cred.Scopes, authz.Permission(sc)) && !slices.Contains(scopes, authz.Permission(sc)) {
			scopes = append(scopes, authz.Permission(sc))
		}
	}
	p.Cred.Scopes = scopes
	if c.ReadOnly {
		p.Cred.Restrictions.WriteMode = authz.WriteRead
	}
	return p, nil
}
