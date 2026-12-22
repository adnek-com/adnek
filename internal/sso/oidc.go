package sso

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/iam"
)

// providerTTL is how long a discovered provider (endpoints and its JWKS cache) is reused. go-oidc refetches the
// JWKS by itself when a token carries an unknown key id, so key rotation needs no restart.
const providerTTL = time.Hour

type cachedProvider struct {
	p  *oidc.Provider
	at time.Time
}

func defaultLookupTXT(ctx context.Context, name string) ([]string, error) {
	return net.DefaultResolver.LookupTXT(ctx, name)
}

// idpContext makes go-oidc and oauth2 use the guarded client. WithoutCancel: the provider keeps the context for
// later JWKS refreshes, which must outlive the request that discovered it.
func (s *Service) idpContext(ctx context.Context) context.Context {
	return oidc.ClientContext(context.WithoutCancel(ctx), s.cfg.HTTP)
}

// provider discovers (and caches) the issuer's OpenID configuration. go-oidc rejects a document whose issuer
// differs from the configured one.
func (s *Service) provider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	s.mu.Lock()
	c, ok := s.providers[issuer]
	s.mu.Unlock()
	if ok && s.now().Sub(c.at) < providerTTL {
		return c.p, nil
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(oidc.ClientContext(dctx, s.cfg.HTTP), issuer)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.providers[issuer] = cachedProvider{p: p, at: s.now()}
	s.mu.Unlock()
	return p, nil
}

func (s *Service) forget(issuer string) {
	s.mu.Lock()
	delete(s.providers, issuer)
	s.mu.Unlock()
}

// TestResult is the outcome of a connection test (discovery and JWKS).
type TestResult struct {
	OK                    bool
	Issuer                string
	AuthorizationEndpoint string
	TokenEndpoint         string
	Keys                  int  // signing keys published at jwks_uri
	GroupsScope           bool // the IdP offers a "groups" scope (requested when groups map to roles)
	Error                 string
}

// Test fetches the issuer's discovery document and JWKS, uncached. It does not check the client credentials;
// "Test sign-in" does.
func (s *Service) Test(ctx context.Context, issuer string) (TestResult, error) {
	issuer, err := s.checkIssuer(issuer)
	if err != nil {
		return TestResult{}, err
	}
	res := TestResult{Issuer: issuer}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(oidc.ClientContext(dctx, s.cfg.HTTP), issuer)
	if err != nil {
		res.Error = "discovery failed: " + idpError(err)
		return res, nil
	}
	var meta struct {
		JWKS   string   `json:"jwks_uri"`
		Scopes []string `json:"scopes_supported"`
	}
	_ = p.Claims(&meta)
	res.AuthorizationEndpoint, res.TokenEndpoint = p.Endpoint().AuthURL, p.Endpoint().TokenURL
	res.GroupsScope = slices.Contains(meta.Scopes, "groups")
	if meta.JWKS == "" {
		res.Error = "the discovery document has no jwks_uri"
		return res, nil
	}
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, meta.JWKS, nil)
	if err != nil {
		res.Error = "invalid jwks_uri"
		return res, nil
	}
	resp, err := s.cfg.HTTP.Do(req)
	if err != nil {
		res.Error = "could not fetch the signing keys: " + idpError(err)
		return res, nil
	}
	defer resp.Body.Close()
	var jwks struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&jwks) != nil {
		res.Error = fmt.Sprintf("the signing keys at %s could not be read (HTTP %d)", meta.JWKS, resp.StatusCode)
		return res, nil
	}
	res.Keys = len(jwks.Keys)
	if res.Keys == 0 {
		res.Error = "the identity provider publishes no signing keys"
		return res, nil
	}
	res.OK = true
	return res, nil
}

// idpError shortens transport errors for people (no Go error chains with addresses).
func idpError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "is not public"):
		return "the issuer resolves to a private address (allow internal IdPs with ADNEK_SSO_PRIVATE_ISSUERS=true)"
	case strings.Contains(msg, "issuer did not match"), strings.Contains(msg, "issuer URL provided"):
		return "the discovery document names a different issuer; copy the issuer URL exactly, including any trailing slash"
	case errors.Is(err, context.DeadlineExceeded), strings.Contains(msg, "timeout"):
		return "the identity provider did not answer in time"
	case strings.Contains(msg, "no such host"):
		return "the issuer host does not resolve"
	case strings.Contains(msg, "connection refused"):
		return "the identity provider refused the connection"
	case errors.Is(err, egress.ErrBodyTooLarge):
		return "the identity provider's answer is larger than 1 MiB"
	}
	// go-oidc puts the IdP's response body into its errors ("404 Not Found: <body>"): never echo it, only the status.
	if m := httpStatusRE.FindString(msg); m != "" {
		return "the identity provider answered HTTP " + m
	}
	return "the identity provider's answer could not be used"
}

var httpStatusRE = regexp.MustCompile(`^[1-5][0-9]{2}\b`)

// Login modes carried in the state cookie.
const (
	modeLogin  = "login"
	modeReauth = "reauth" // step-up: the IdP is asked to authenticate again (prompt=login, max_age=0)
	modeTest   = "test"   // an owner tests the connection: nothing is provisioned, no session is created
)

// loginState travels sealed in the __Host-adnek_sso (SAML: __Host-adnek_saml) cookie from start to callback (no server-side state).
type loginState struct {
	Conn     int64  `json:"c"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`           // PKCE code verifier
	Request  string `json:"q,omitempty"` // SAML: the AuthnRequest ID the response must answer
	Return   string `json:"r"`
	Mode     string `json:"m"`
	User     int64  `json:"u,omitempty"` // the user the browser was signed in as at the start (0: none)
	Exp      int64  `json:"e"`
}

// stateTTL bounds a sign-in at the IdP.
const stateTTL = 10 * time.Minute

func (s *Service) oauthConfig(ctx context.Context, c Connection) (*oauth2.Config, *oidc.Provider, error) {
	p, err := s.provider(s.idpContext(ctx), c.Issuer)
	if err != nil {
		return nil, nil, err
	}
	secret, err := s.cfg.Sealer.Open(c.SecretEnc, iam.SealedIn(clientSecretColumn, int64(c.OrgID)))
	if err != nil {
		return nil, nil, fmt.Errorf("sso: client secret: %w", err)
	}
	scopes := []string{oidc.ScopeOpenID, "email", "profile"}
	if len(c.RoleMapping) > 0 {
		var meta struct {
			Scopes []string `json:"scopes_supported"`
		}
		if p.Claims(&meta) == nil && slices.Contains(meta.Scopes, "groups") {
			scopes = append(scopes, "groups")
		}
	}
	return &oauth2.Config{ClientID: c.ClientID, ClientSecret: string(secret), Endpoint: p.Endpoint(),
		RedirectURL: s.CallbackURL(), Scopes: scopes}, p, nil
}

// begin builds the IdP authorization URL and the sealed state.
func (s *Service) begin(ctx context.Context, c Connection, mode, returnTo string, user int64) (string, string, error) {
	cfg, _, err := s.oauthConfig(ctx, c)
	if err != nil {
		return "", "", err
	}
	st := loginState{Conn: c.ID, State: randomString(), Nonce: randomString(), Verifier: oauth2.GenerateVerifier(),
		Return: returnTo, Mode: mode, User: user, Exp: s.now().Add(stateTTL).Unix()}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier), oidc.Nonce(st.Nonce)}
	if mode == modeReauth || mode == modeTest {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"), oauth2.SetAuthURLParam("max_age", "0"))
	}
	sealed, err := s.sealState(st)
	return cfg.AuthCodeURL(st.State, opts...), sealed, err
}

// openState decrypts and checks the cookie against the state the IdP sent back.
func (s *Service) openState(cookie, state string) (loginState, bool) {
	var st loginState
	raw, err := base64.RawURLEncoding.DecodeString(cookie)
	if err != nil {
		return st, false
	}
	b, err := s.cfg.Sealer.Open(raw, stateBinding)
	if err != nil || json.Unmarshal(b, &st) != nil {
		return st, false
	}
	ok := subtle.ConstantTimeCompare([]byte(st.State), []byte(state)) == 1 && s.now().Unix() <= st.Exp
	return st, ok
}

// Identity is what a verified ID token says about the user.
type Identity struct {
	Subject  string
	Email    string
	Name     string
	Groups   []string
	AAL      uint8  // set by applyMFA
	MFA      string // two-step evidence from the IdP ("" = none), recorded on the session
	AuthTime time.Time
}

// errCode is a sign-in failure with the code shown to the user (login page) and recorded in the audit log.
type errCode struct {
	code string
	err  error
}

func (e *errCode) Error() string {
	if e.err == nil {
		return "sso: " + e.code
	}
	return "sso: " + e.code + ": " + e.err.Error()
}

func fail(code string, err error) error { return &errCode{code: code, err: err} }

// exchange redeems the code (with the PKCE verifier) and verifies the ID token: signature against the IdP's
// JWKS, iss, aud, exp (go-oidc), nonce and a verified email address.
func (s *Service) exchange(ctx context.Context, c Connection, st loginState, code string) (Identity, error) {
	cfg, p, err := s.oauthConfig(ctx, c)
	if err != nil {
		return Identity{}, fail("config", err)
	}
	ectx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tok, err := cfg.Exchange(oidc.ClientContext(ectx, s.cfg.HTTP), code, oauth2.VerifierOption(st.Verifier))
	if err != nil {
		return Identity{}, fail("token", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return Identity{}, fail("token", errors.New("no id_token in the token response"))
	}
	idt, err := p.VerifierContext(s.idpContext(ctx), &oidc.Config{ClientID: c.ClientID, Now: s.now}).Verify(ectx, raw)
	if err != nil {
		return Identity{}, fail("token", err)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(st.Nonce)) != 1 {
		return Identity{}, fail("token", errors.New("nonce mismatch"))
	}
	var all map[string]any
	if err := idt.Claims(&all); err != nil {
		return Identity{}, fail("token", err)
	}
	email, _ := all["email"].(string)
	id := Identity{Subject: idt.Subject, Email: strings.ToLower(strings.TrimSpace(email))}
	id.Name, _ = all["name"].(string)
	// email_verified is required (Entra ID sends xms_edov instead: the email domain is owner-verified).
	if id.Email == "" || !(truthy(all["email_verified"]) || truthy(all["xms_edov"])) {
		return id, fail("email_unverified", nil)
	}
	id.Groups = stringList(all[c.GroupsClaim])
	acr, _ := all["acr"].(string)
	id.MFA = mfaEvidence(c, "acr", stringList(all["amr"]), []string{acr})
	if at, ok := all["auth_time"].(float64); ok && at > 0 {
		id.AuthTime = time.Unix(int64(at), 0)
	}
	return id, nil
}

func truthy(v any) bool { return v == true || v == "true" }

// stringList reads a claim that is a string or a list of strings.
func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// mappedRole is the highest role any of groups maps to ("" = none).
func mappedRole(m []RoleMap, groups []string) authz.OrgRole {
	best := authz.OrgRole("")
	for _, rm := range m {
		if !slices.Contains(groups, rm.Group) {
			continue
		}
		if best == "" || slices.Index(authz.OrgRoles, rm.Role) < slices.Index(authz.OrgRoles, best) {
			best = rm.Role
		}
	}
	return best
}
