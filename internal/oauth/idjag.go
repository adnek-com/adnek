package oauth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sso"
)

// Enterprise-Managed Authorization (MCP extension; draft-ietf-oauth-identity-assertion-authz-grant): a client presents an
// Identity Assertion JWT Authorization Grant (ID-JAG) from an org's identity provider with grant_type
// urn:ietf:params:oauth:grant-type:jwt-bearer and gets an access token for /mcp as the member, without a consent screen:
// the enterprise's IdP policy decided. Scopes are those the ID-JAG asks for that the member's role grants and the org's
// MCP scope ceiling covers, exactly as on the consent screen. The grant is an ordinary OAuth grant (listed and revocable
// under Connected apps and AI access) that ends with its single access token; there is no refresh token (spec §4.4.4),
// the client asks the IdP for a new ID-JAG.

// IDJAGVerifier verifies ID-JAGs; *sso.Service implements it.
type IDJAGVerifier interface {
	VerifyIDJAG(ctx context.Context, raw, audience string) (sso.IDJAG, error)
}

// confidentialClient authenticates the client of a jwt-bearer request: it must be a registered client that
// authenticates (private_key_jwt; adnek has no sender-constrained ID-JAGs), spec §4.4. Failures answer invalid_client.
func (s *Server) confidentialClient(w http.ResponseWriter, r *http.Request) (Client, bool) {
	id, ok := clientIDOf(r)
	if !ok {
		invalidClient(w, r, "client_id, Basic user and client assertion name different clients")
		return Client{}, false
	}
	c, err := s.client(r, id)
	var rl *rateLimitedError
	switch {
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", retryAfter(rl.retryAfter))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return Client{}, false
	case errors.Is(err, errInvalidClient):
		invalidClient(w, r, err.Error())
		return Client{}, false
	case err != nil:
		s.serverError(w, r, err)
		return Client{}, false
	case c.AuthMethod == "none":
		invalidClient(w, r, "identity assertion grants need client authentication: publish jwks and token_endpoint_auth_method private_key_jwt in the client metadata")
		return Client{}, false
	}
	if err := s.authenticate(r.PostForm, c); err != nil {
		invalidClient(w, r, err.Error())
		return Client{}, false
	}
	return c, true
}

// jwtBearer is grant_type urn:ietf:params:oauth:grant-type:jwt-bearer with an ID-JAG assertion.
func (s *Server) jwtBearer(w http.ResponseWriter, r *http.Request) {
	if s.d.IDJAG == nil {
		tokenError(w, "unsupported_grant_type", "identity assertion grants need single sign-on (ADNEK_SECRET_KEY)")
		return
	}
	c, ok := s.confidentialClient(w, r)
	if !ok {
		return
	}
	ctx, f := r.Context(), r.PostForm
	j, err := s.d.IDJAG.VerifyIDJAG(ctx, f.Get("assertion"), s.issuer)
	if errors.Is(err, sso.ErrIDJAG) {
		s.audit(ctx, r, audit.Event{Action: "oauth.id_jag_refused", Outcome: audit.Denied, TargetType: "oauth_client", TargetID: c.ID,
			Details: map[string]any{"client_id": c.ID, "reason": err.Error()}})
		tokenError(w, "invalid_grant", err.Error())
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx = authz.WithTenant(ctx, j.OrgID) // the member's org, which the IdP's signature and the identity link vouch for
	ev := audit.Event{OrgID: j.OrgID, ActorID: j.UserID, Action: "oauth.id_jag_exchanged", TargetType: "oauth_client", TargetID: c.ID,
		Details: map[string]any{"client_id": c.ID, "sso_connection_id": j.ConnectionID, "jti": j.JTI}}
	deny := func(code, desc string) {
		ev.Outcome, ev.Details["reason"] = audit.Denied, desc
		s.audit(ctx, r, ev)
		tokenError(w, code, desc)
	}
	if j.ClientID != c.ID {
		deny("invalid_grant", "the ID-JAG was issued to another client")
		return
	}
	// The resource: the request's, else the ID-JAG's; /mcp or /mcp/readonly only, and one the ID-JAG names if it names any.
	res := f.Get("resource")
	if res == "" && len(j.Resources) > 0 {
		res = j.Resources[0]
	}
	readOnly := res != "" && canonical(res) == canonical(s.MCPReadOnlyResource())
	if res != "" && canonical(res) != canonical(s.mcp) && !readOnly {
		deny("invalid_target", "identity assertion grants are for MCP: resource must be "+s.mcp+" or "+s.MCPReadOnlyResource())
		return
	}
	if j.Resources != nil && !slices.ContainsFunc(j.Resources, func(v string) bool { return res != "" && canonical(v) == canonical(res) }) {
		deny("invalid_target", "the ID-JAG does not name this resource")
		return
	}
	asked := idjagScopes(j.Scope)
	if asked == nil {
		deny("invalid_scope", "the ID-JAG asks for no scope adnek grants to MCP clients")
		return
	}
	if sc := f.Get("scope"); sc != "" { // may narrow the ID-JAG's scopes, never widen them
		narrow, err := parseScope(sc, true)
		if err != nil {
			deny("invalid_scope", err.Error())
			return
		}
		for _, p := range narrow {
			if !slices.Contains(asked, p) {
				deny("invalid_scope", "scope "+string(p)+" exceeds the ID-JAG")
				return
			}
		}
		asked = narrow
	}
	p, org, err := s.member(ctx, j.UserID, j.OrgID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if org == nil {
		deny("access_denied", "the user is not an active member of the organization")
		return
	}
	ar := &authRequest{client: c, resource: s.mcp, scopes: asked}
	cos, err := s.consentOrgs(r.WithContext(ctx), p, ar)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	i := slices.IndexFunc(cos, func(co ConsentOrg) bool { return co.ID == j.OrgID })
	if i < 0 || !cos[i].Available {
		reason := "no_scopes"
		if i >= 0 {
			reason = cos[i].Reason
		}
		deny("access_denied", "the organization does not allow this ("+reason+")")
		return
	}
	now := s.now()
	g := Grant{OrgID: j.OrgID, UserID: j.UserID, ClientID: c.ID, Resource: s.mcp, Scopes: cos[i].Scopes, RefreshDays: 1,
		ExpiresAt: now.Add(AccessTTL)}
	if readOnly {
		g.Restrictions.WriteMode = authz.WriteRead
	}
	at := iam.NewToken(PrefixAccess)
	g, err = s.d.Store.IssueOAuthGrant(ctx, g, Token{Hash: sha(at), Kind: KindAccess, ExpiresAt: g.ExpiresAt})
	if errors.Is(err, iam.ErrNotFound) {
		deny("access_denied", "the user is no longer a member of the organization")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ev.CredentialID, ev.Details["scopes"], ev.Details["resource"] = g.ID, g.Scopes, res
	s.audit(ctx, r, ev)
	sc := make([]string, len(g.Scopes))
	for k, p := range g.Scopes {
		sc[k] = string(p)
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, tokenResponse{AccessToken: at, TokenType: "Bearer", ExpiresIn: int(AccessTTL / time.Second),
		Scope: strings.Join(sc, " ")})
}

// member returns the principal of an active user in org as the consent screen sees it (grants and policies), and the
// org's membership; nil when the user is disabled, unknown or not a member.
func (s *Server) member(ctx context.Context, userID int64, org uint32) (authz.Principal, *authz.Membership, error) {
	u, err := s.d.Store.UserByID(ctx, userID)
	if errors.Is(err, iam.ErrNotFound) {
		return authz.Principal{}, nil, nil
	}
	if err != nil {
		return authz.Principal{}, nil, err
	}
	grants, pols, err := s.d.Store.UserGrants(ctx, userID)
	if err != nil {
		return authz.Principal{}, nil, err
	}
	m, ok := grants.Orgs[org]
	if !ok || u.Status != "active" {
		return authz.Principal{}, nil, nil
	}
	// Only this org: the consent evaluation must not offer the member's other orgs. AAL as the token will have it.
	grants.Orgs = map[uint32]authz.Membership{org: m}
	aal := uint8(1)
	if u.HasSecondFactor() {
		aal = 2
	}
	return authz.Principal{Kind: authz.KindUser, UserID: userID, AuthMethod: "token", AAL: aal, Grants: grants, Policies: pols}, &m, nil
}

// idjagScopes reads an ID-JAG's scope claim: the scopes adnek grants to MCP clients, others (an IdP's own) ignored, as
// the granted set may be a subset (spec §4.4). No claim means DefaultScope; a claim with none of them, nil.
func idjagScopes(v string) []authz.Permission {
	if strings.TrimSpace(v) == "" {
		return []authz.Permission{DefaultScope}
	}
	var out []authz.Permission
	for f := range strings.FieldsSeq(v) {
		if p, err := parseScope(f, true); err == nil && f != "offline_access" && !slices.Contains(out, p[0]) {
			out = append(out, p[0])
		}
	}
	return out
}
