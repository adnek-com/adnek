package oauth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// tokenResponse is the RFC 6749 §5.1 success body. Scope is always present: the granted set (§7.5).
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"` // not for client_credentials and jwt-bearer
	Scope        string `json:"scope"`
}

func tokenError(w http.ResponseWriter, code, desc string) {
	status := http.StatusBadRequest
	if code == "invalid_client" {
		status = http.StatusUnauthorized
	}
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// parseForm reads the token endpoint's form body (64 KB at most).
func parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		tokenError(w, "invalid_request", "invalid form body")
		return false
	}
	return true
}

// formClient parses the form and returns the registered client authenticating the request: a public client by its
// client_id, a private_key_jwt client (a metadata document with jwks) by its client assertion (clientauth.go).
func (s *Server) formClient(w http.ResponseWriter, r *http.Request) (Client, bool) {
	if !parseForm(w, r) {
		return Client{}, false
	}
	id, ok := clientIDOf(r)
	if !ok {
		invalidClient(w, r, "client_id, Basic user and client assertion name different clients")
		return Client{}, false
	}
	c, err := s.d.Store.OAuthClient(r.Context(), id)
	switch {
	case errors.Is(err, iam.ErrNotFound) || (err == nil && c.DisabledAt != nil):
		invalidClient(w, r, "unknown client")
		return Client{}, false
	case err != nil:
		s.serverError(w, r, err)
		return Client{}, false
	}
	if err := s.authenticate(r.PostForm, c); err != nil {
		invalidClient(w, r, err.Error())
		return Client{}, false
	}
	return c, true
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.d.Log.ErrorContext(r.Context(), "oauth", "path", r.URL.Path, "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
}

// handleToken is the token endpoint: authorization_code and refresh_token grants, client_credentials for agents'
// OAuth clients (agent.go) and jwt-bearer with an ID-JAG (idjag.go).
func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		return
	}
	switch r.PostForm.Get("grant_type") {
	case GrantClientCredentials:
		s.clientCredentials(w, r)
		return
	case GrantJWTBearer:
		s.jwtBearer(w, r)
		return
	}
	c, ok := s.formClient(w, r)
	if !ok {
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		s.exchangeCode(w, r, c)
	case "refresh_token":
		s.refresh(w, r, c)
	default:
		tokenError(w, "unsupported_grant_type", "grant_type must be authorization_code, refresh_token, client_credentials or "+GrantJWTBearer)
	}
}

func (s *Server) exchangeCode(w http.ResponseWriter, r *http.Request, cl Client) {
	ctx, f := r.Context(), r.PostForm
	code, err := s.d.Store.OAuthCode(ctx, sha(f.Get("code")))
	if errors.Is(err, iam.ErrNotFound) {
		tokenError(w, "invalid_grant", "unknown authorization code")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// The code's org (the store found it by the code hash, migration 00047): redeeming, or revoking on reuse, runs
	// scoped to it under the row-level security of oauth_codes and oauth_grants.
	ctx = authz.WithTenant(ctx, code.OrgID)
	if code.ClientID != cl.ID { // before the replay check: another client's code never revokes its grant
		tokenError(w, "invalid_grant", "authorization code was issued to another client")
		return
	}
	if code.UsedAt != nil {
		s.replay(ctx, r, code.GrantID, code.UserID, code.OrgID, cl.ID, "oauth.code_reuse")
		tokenError(w, "invalid_grant", "authorization code was already used; the grant has been revoked")
		return
	}
	switch {
	case !s.now().Before(code.ExpiresAt):
		tokenError(w, "invalid_grant", "authorization code expired")
		return
	case f.Has("redirect_uri") && f.Get("redirect_uri") != code.RedirectURI:
		tokenError(w, "invalid_grant", "redirect_uri does not match the authorization request")
		return
	case !verifyPKCE(f.Get("code_verifier"), code.CodeChallenge):
		tokenError(w, "invalid_grant", "code_verifier does not match the code_challenge")
		return
	}
	if res := f.Get("resource"); res != "" && !s.sameResource(res, code.Resource) {
		tokenError(w, "invalid_target", "resource does not match the authorization request")
		return
	}
	now := s.now()
	g := Grant{OrgID: code.OrgID, UserID: code.UserID, ClientID: cl.ID, Resource: code.Resource, Scopes: code.Scopes,
		SiteIDs: code.SiteIDs, RefreshDays: code.RefreshDays, ExpiresAt: now.Add(MaxGrantAge), Restrictions: code.Restrictions,
		AALFromIdP: code.AALFromIdP}
	at, rt, access, refresh := s.newPair(now, g)
	g, err = s.d.Store.RedeemOAuthCode(ctx, code.Hash, g, access, refresh)
	switch {
	case errors.Is(err, ErrUsed):
		tokenError(w, "invalid_grant", "authorization code was already used")
		return
	case errors.Is(err, iam.ErrNotFound): // the membership is gone since the consent
		tokenError(w, "invalid_grant", "the user is no longer a member of the organisation")
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.issue(w, at, rt, g)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request, cl Client) {
	ctx, f := r.Context(), r.PostForm
	plain := f.Get("refresh_token")
	if p, ok := iam.ParseToken(plain); !ok || p != PrefixRefresh {
		tokenError(w, "invalid_grant", "invalid refresh token")
		return
	}
	t, g, err := s.d.Store.OAuthToken(ctx, sha(plain))
	if errors.Is(err, iam.ErrNotFound) {
		tokenError(w, "invalid_grant", "invalid refresh token")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx = authz.WithTenant(ctx, g.OrgID) // the grant's org: row-level security on oauth_grants (migration 00046)
	now := s.now()
	switch {
	case t.Kind != KindRefresh || g.ClientID != cl.ID || g.RevokedAt != nil:
		tokenError(w, "invalid_grant", "invalid refresh token")
		return
	case t.UsedAt != nil:
		s.replay(ctx, r, g.ID, g.UserID, g.OrgID, cl.ID, "oauth.refresh_reuse")
		tokenError(w, "invalid_grant", "refresh token was already used; the grant has been revoked")
		return
	case !now.Before(t.ExpiresAt) || !now.Before(g.ExpiresAt):
		tokenError(w, "invalid_grant", "refresh token expired")
		return
	}
	if res := f.Get("resource"); res != "" && !s.sameResource(res, g.Resource) {
		tokenError(w, "invalid_target", "resource does not match the grant")
		return
	}
	// A scope may narrow the new access token, never widen the grant (RFC 6749 §6, §7.5); the refresh token keeps the
	// grant's scopes.
	var narrowed []authz.Permission
	for p := range strings.FieldsSeq(f.Get("scope")) {
		if p == "offline_access" {
			continue
		}
		if !authz.Covers(g.Scopes, authz.Permission(p)) {
			tokenError(w, "invalid_scope", "scope "+p+" exceeds the grant")
			return
		}
		if !slices.Contains(narrowed, authz.Permission(p)) {
			narrowed = append(narrowed, authz.Permission(p))
		}
	}
	at, rt, access, refresh := s.newPair(now, g)
	access.Scopes = narrowed
	err = s.d.Store.RotateOAuthRefresh(ctx, t.Hash, access, refresh)
	if errors.Is(err, ErrUsed) {
		s.replay(ctx, r, g.ID, g.UserID, g.OrgID, cl.ID, "oauth.refresh_reuse")
		tokenError(w, "invalid_grant", "refresh token was already used; the grant has been revoked")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if narrowed != nil {
		g.Scopes = narrowed // the scope the response reports is the access token's
	}
	s.issue(w, at, rt, g)
}

// newPair creates an access token (1 h) and a refresh token (sliding RefreshDays, capped at the grant's end).
func (s *Server) newPair(now time.Time, g Grant) (at, rt string, access, refresh Token) {
	at, rt = iam.NewToken(PrefixAccess), iam.NewToken(PrefixRefresh)
	rexp := now.Add(time.Duration(g.RefreshDays) * 24 * time.Hour)
	if g.ExpiresAt.Before(rexp) {
		rexp = g.ExpiresAt
	}
	return at, rt, Token{Hash: sha(at), GrantID: g.ID, Kind: KindAccess, ExpiresAt: now.Add(AccessTTL)},
		Token{Hash: sha(rt), GrantID: g.ID, Kind: KindRefresh, ExpiresAt: rexp}
}

func (s *Server) issue(w http.ResponseWriter, at, rt string, g Grant) {
	sc := make([]string, len(g.Scopes))
	for i, p := range g.Scopes {
		sc[i] = string(p)
	}
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, tokenResponse{AccessToken: at, TokenType: "Bearer", ExpiresIn: int(AccessTTL / time.Second),
		RefreshToken: rt, Scope: strings.Join(sc, " ")})
}

// replay revokes the grant of a reused code or refresh token and audits it (§7.4, §7.5).
func (s *Server) replay(ctx context.Context, r *http.Request, grantID, userID int64, org uint32, clientID, action string) {
	if grantID != 0 {
		if err := s.d.Store.RevokeOAuthGrant(ctx, grantID); err != nil {
			s.d.Log.ErrorContext(ctx, "oauth revoke after replay", "err", err)
		}
	}
	s.audit(ctx, r, audit.Event{OrgID: org, ActorID: userID, CredentialID: grantID, Action: action, Outcome: audit.Denied,
		TargetType: "oauth_grant", Details: map[string]any{"client_id": clientID}})
}

// handleRevoke is RFC 7009. Revoking an access or refresh token revokes its whole grant. Unknown tokens and
// tokens of other clients get 200 as well.
func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	c, ok := s.formClient(w, r)
	if !ok {
		return
	}
	plain := r.PostForm.Get("token")
	if p, ok := iam.ParseToken(plain); ok && (p == PrefixAccess || p == PrefixRefresh) {
		_, g, err := s.d.Store.OAuthToken(r.Context(), sha(plain))
		switch {
		case err == nil && g.ClientID == c.ID && g.RevokedAt == nil:
			if err := s.d.Store.RevokeOAuthGrant(authz.WithTenant(r.Context(), g.OrgID), g.ID); err != nil {
				s.serverError(w, r, err)
				return
			}
			s.audit(r.Context(), r, audit.Event{OrgID: g.OrgID, ActorID: g.UserID, CredentialID: g.ID, Action: "oauth.revoked",
				TargetType: "oauth_grant", Details: map[string]any{"client_id": c.ID, "by": "client"}})
		case err != nil && !errors.Is(err, iam.ErrNotFound):
			s.serverError(w, r, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// handleRegister is Dynamic Client Registration (RFC 7591) for compatibility: public clients only, redirect URIs
// https or loopback http (not for application_type web), 10 registrations per hour per IP (§7.3).
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	key, now := iam.IPKey(s.d.ClientIP(r)), s.now()
	if ra, blocked := s.dcrLimiter.Blocked(key, now); blocked {
		w.Header().Set("Retry-After", retryAfter(ra))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return
	}
	s.dcrLimiter.Add(key, now)
	var m oauthex.ClientRegistrationMetadata
	body, err := readBody(w, r)
	if err == nil {
		err = json.Unmarshal(body, &m)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client_metadata", "error_description": "invalid JSON body"})
		return
	}
	regErr := func(code, desc string) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code, "error_description": desc})
	}
	if len(m.RedirectURIs) == 0 {
		regErr("invalid_redirect_uri", "redirect_uris is required")
		return
	}
	for _, ru := range m.RedirectURIs {
		if !validRedirectURI(ru, m.ApplicationType != "web") {
			regErr("invalid_redirect_uri", "redirect_uri "+ru+" must be https, or http on a loopback host for native clients")
			return
		}
	}
	if m.ApplicationType != "" && m.ApplicationType != "web" && m.ApplicationType != "native" {
		regErr("invalid_client_metadata", "application_type must be web or native")
		return
	}
	for _, gt := range m.GrantTypes {
		if gt != "authorization_code" && gt != "refresh_token" {
			regErr("invalid_client_metadata", "grant_types may only contain authorization_code and refresh_token")
			return
		}
	}
	for _, rt := range m.ResponseTypes {
		if rt != "code" {
			regErr("invalid_client_metadata", "response_types may only contain code")
			return
		}
	}
	if sc := strings.TrimSpace(m.Scope); sc != "" {
		if _, err := parseScope(sc, true); err != nil { // the client may later ask for /mcp
			regErr("invalid_client_metadata", err.Error())
			return
		}
	}
	name := strings.TrimSpace(m.ClientName)
	if name == "" {
		name = "Unnamed client"
	}
	c := Client{ID: "dcr_" + rand.Text(), Registration: RegDCR, Name: name, ClientURI: httpsOnly(m.ClientURI),
		LogoURI: httpsOnly(m.LogoURI), RedirectURIs: m.RedirectURIs, AuthMethod: "none", Metadata: body}
	if err := s.d.Store.CreateOAuthClient(r.Context(), c); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r.Context(), r, audit.Event{Action: "oauth.client_registered", TargetType: "oauth_client", TargetID: c.ID,
		Details: map[string]any{"client_id": c.ID, "client_name": name}})
	resp := oauthex.ClientRegistrationResponse{ClientID: c.ID, ClientIDIssuedAt: now}
	resp.ClientRegistrationMetadata = oauthex.ClientRegistrationMetadata{
		RedirectURIs: c.RedirectURIs, TokenEndpointAuthMethod: "none", ClientName: name, ClientURI: c.ClientURI,
		LogoURI: c.LogoURI, ApplicationType: m.ApplicationType,
		GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
	}
	writeJSON(w, http.StatusCreated, &resp)
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
}

func retryAfter(d time.Duration) string { return strconv.Itoa(int(d/time.Second) + 1) }
