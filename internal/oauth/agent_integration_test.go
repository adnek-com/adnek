//go:build integration

package oauth_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/sso"
)

// p4 is the authorization server with agents' OAuth clients and identity assertion grants on a real database: an
// adnek on httptest whose /mcp stands in for the MCP endpoint, an OIDC identity provider (discovery and JWKS) the org
// trusts, and a Client ID Metadata Document client that authenticates with private_key_jwt.
type p4 struct {
	*env
	svc       *iam.Service
	sso       *sso.Service
	srv       *oauth.Server
	base      string
	idp       string
	idpKey    *rsa.PrivateKey
	client    string // client_id (metadata document URL) of the private_key_jwt client
	clientKey *ecdsa.PrivateKey
	conn      sso.Connection
}

func setupP4(t *testing.T) *p4 {
	t.Helper()
	e := setup(t)
	key := bytes.Repeat([]byte{1}, 32)
	svc, err := iam.New(e.db, iam.Config{SecretKey: key})
	if err != nil {
		t.Fatal(err)
	}
	p := &p4{env: e, svc: svc}

	// The identity provider.
	if p.idpKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	idp := http.NewServeMux()
	idpTS := httptest.NewServer(idp)
	t.Cleanup(idpTS.Close)
	p.idp = idpTS.URL
	idp.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": p.idp, "authorization_endpoint": p.idp + "/authorize",
			"token_endpoint": p.idp + "/token", "jwks_uri": p.idp + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	idp.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.idpKey.PublicKey, KeyID: "r1", Algorithm: "RS256", Use: "sig"}}})
	})
	sealer, err := iam.NewSealer(key)
	if err != nil {
		t.Fatal(err)
	}

	// The confidential client's metadata document.
	if p.clientKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	docs := http.NewServeMux()
	docTS := httptest.NewTLSServer(docs)
	t.Cleanup(docTS.Close)
	p.client = docTS.URL + "/enterprise.json"
	docs.HandleFunc("GET /enterprise.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": p.client, "client_name": "Enterprise Assistant",
			"redirect_uris": []string{"https://assistant.example/cb"}, "token_endpoint_auth_method": "private_key_jwt",
			"jwks": jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.clientKey.PublicKey, KeyID: "c1", Algorithm: "ES256", Use: "sig"}}}})
	})
	docs.HandleFunc("GET /client.json", func(w http.ResponseWriter, _ *http.Request) { // a public client
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Public","redirect_uris":["http://127.0.0.1/cb"]}`, docTS.URL+"/client.json")
	})

	ts := httptest.NewUnstartedServer(nil)
	p.base = "http://" + ts.Listener.Addr().String()
	if p.sso, err = sso.New(e.db, svc, sso.Config{BaseURL: p.base, Sealer: sealer, HTTP: http.DefaultClient, AllowHTTP: true}); err != nil {
		t.Fatal(err)
	}
	p.srv, err = oauth.New(oauth.Config{BaseURL: p.base, TokenKey: []byte("agent token key")}, oauth.Deps{
		Store: e.db, Audit: e.audit, CIMDClient: docTS.Client(), Agents: svc, IDJAG: p.sso})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	p.srv.Mount(mux)
	mux.HandleFunc("/mcp", p.protected)
	mux.HandleFunc("/api/v1/me", p.protected)
	ts.Config.Handler = mux
	ts.Start()
	t.Cleanup(ts.Close)

	s, err := p.sso.Save(e.ctx, e.user.ID, e.org, sso.Input{Issuer: p.idp, ClientID: "adnek", ClientSecret: "s", Enabled: true,
		DefaultRole: authz.RoleViewer, IDJAG: true})
	if err != nil {
		t.Fatal(err)
	}
	p.conn = *s.Connection
	return p
}

// protected stands in for /mcp and /api/v1 behind internal/auth: the token for this path's resource, the caller's
// address for agents' networks.
func (p *p4) protected(w http.ResponseWriter, r *http.Request) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	res := p.srv.MCPResource()
	if strings.HasPrefix(r.URL.Path, "/api/") {
		res = p.srv.APIResource()
	}
	ap, _ := netip.ParseAddrPort(r.RemoteAddr)
	pr, err := p.srv.VerifyToken(iam.WithClientIP(r.Context(), ap.Addr()), tok, res)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": pr.Kind, "user": pr.UserID, "sa": pr.ServiceAccountID, "scopes": pr.Cred.Scopes,
		"write_mode": pr.Cred.Restrictions.WriteMode, "max_range_days": pr.Cred.Restrictions.MaxRangeDays, "client": pr.Cred.ClientID,
		"aal": pr.AAL, "mfa_org": pr.MFAOrgID})
}

func (p *p4) token(t *testing.T, f url.Values, basic ...string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequestWithContext(p.ctx, http.MethodPost, p.base+"/oauth/token", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if len(basic) == 2 {
		req.SetBasicAuth(basic[0], basic[1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

// call presents tok at path (/mcp or /api/v1/me) and returns the status and the principal it resolved to.
func (p *p4) call(t *testing.T, path, tok string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequestWithContext(p.ctx, http.MethodPost, p.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func sign(t *testing.T, alg jose.SignatureAlgorithm, key any, kid, typ string, claims map[string]any) string {
	t.Helper()
	opts := (&jose.SignerOptions{}).WithHeader("kid", kid)
	if typ != "" {
		opts = opts.WithType(jose.ContentType(typ))
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(claims)
	jws, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}

// clientAssertion is a private_key_jwt assertion of clientID for this server.
func (p *p4) clientAssertion(t *testing.T, key *ecdsa.PrivateKey, kid, clientID string, override map[string]any) string {
	now := time.Now()
	c := map[string]any{"iss": clientID, "sub": clientID, "aud": p.base, "exp": now.Add(2 * time.Minute).Unix(), "iat": now.Unix(), "jti": rand.Text()}
	for k, v := range override {
		c[k] = v
	}
	return sign(t, jose.ES256, key, kid, "", c)
}

func scopesOf(m map[string]any) string {
	var out []string
	for _, s := range m["scopes"].([]any) {
		out = append(out, s.(string))
	}
	return strings.Join(out, " ")
}

// TestAgentClientCredentials: an agent's OAuth client gets short-lived MCP tokens that act exactly as the agent's
// adks_ tokens (role, scopes, restrictions, supervision, networks) and die with the client.
func TestAgentClientCredentials(t *testing.T) {
	p := setupP4(t)
	ctx, system := p.ctx, authz.Principal{Kind: authz.KindSystem}
	sa, err := p.svc.CreateServiceAccount(ctx, system, iam.NewServiceAccount{OrgID: p.org, Name: "Hermes", Kind: "agent",
		Role: authz.RoleAnalyst, SupervisorUserID: p.user.ID, Group: "hermes"})
	if err != nil {
		t.Fatal(err)
	}
	secret, cl, err := p.svc.CreateServiceToken(ctx, system, sa.ID, iam.TokenRequest{OrgID: p.org, Name: "hermes oauth",
		Scopes: []authz.Permission{authz.StatsRead, authz.ConfigWrite}, Restrictions: authz.Restrictions{MaxRangeDays: 31}, OAuthClient: true})
	if err != nil || secret == "" || !strings.HasPrefix(cl.OAuthClientID, iam.PrefixClientID) {
		t.Fatalf("create client = %q %+v %v", secret, cl, err)
	}
	if _, err := p.svc.VerifyToken(ctx, secret); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Fatalf("the client secret as a bearer token: %v", err)
	}
	if _, _, err := p.svc.CreateServiceToken(ctx, system, sa.ID, iam.TokenRequest{OrgID: p.org, Name: "x",
		Scopes: []authz.Permission{authz.StatsRead}, OAuthClient: true, ClientJWKS: []byte(`{"keys":[{"kty":"oct","k":"AAAA"}]}`)}); !errors.Is(err, iam.ErrInvalidInput) {
		t.Fatalf("a symmetric key was accepted: %v", err)
	}
	integ, _ := p.svc.CreateServiceAccount(ctx, system, iam.NewServiceAccount{OrgID: p.org, Name: "CI", Role: authz.RoleViewer})
	if _, _, err := p.svc.CreateServiceToken(ctx, system, integ.ID, iam.TokenRequest{OrgID: p.org, Name: "x",
		Scopes: []authz.Permission{authz.StatsRead}, OAuthClient: true}); !errors.Is(err, iam.ErrInvalidInput) {
		t.Fatalf("an OAuth client for a non-agent: %v", err)
	}

	cc := func(extra url.Values) url.Values {
		f := url.Values{"grant_type": {"client_credentials"}, "client_id": {cl.OAuthClientID}, "client_secret": {secret}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	code, m := p.token(t, cc(url.Values{"resource": {p.base + "/mcp"}}))
	if code != http.StatusOK || m["refresh_token"] != nil || m["expires_in"] != float64(oauth.AgentTokenTTL/time.Second) {
		t.Fatalf("client_credentials = %d %v", code, m)
	}
	tok := m["access_token"].(string)
	code, who := p.call(t, "/mcp", tok)
	if code != http.StatusOK || who["kind"] != float64(authz.KindServiceAccount) || who["sa"] != float64(sa.ID) ||
		who["write_mode"] != string(authz.WritePropose) || who["max_range_days"] != float64(31) || who["client"] != cl.OAuthClientID ||
		scopesOf(who) != "stats:read config:write" {
		t.Fatalf("/mcp with the agent token = %d %v", code, who)
	}
	if code, _ := p.call(t, "/api/v1/me", tok); code != http.StatusUnauthorized {
		t.Fatalf("agent token on /api/v1 = %d (agents are MCP only)", code)
	}
	if code, m := p.token(t, cc(url.Values{"resource": {p.base + "/api/v1"}})); code != 400 || m["error"] != "invalid_target" {
		t.Fatalf("resource /api/v1 = %d %v", code, m)
	}
	if code, m := p.token(t, cc(url.Values{"resource": {p.base + "/mcp"}, "client_secret": {"wrong"}})); code != 401 || m["error"] != "invalid_client" {
		t.Fatalf("wrong secret = %d %v", code, m)
	}
	// Basic authentication and /mcp/readonly: write mode read.
	code, m = p.token(t, url.Values{"grant_type": {"client_credentials"}, "resource": {p.base + "/mcp/readonly"}}, cl.OAuthClientID, secret)
	if code != http.StatusOK {
		t.Fatalf("basic = %d %v", code, m)
	}
	if code, who := p.call(t, "/mcp", m["access_token"].(string)); code != 200 || who["write_mode"] != string(authz.WriteRead) {
		t.Fatalf("readonly token = %d %v", code, who)
	}
	if !p.audit.has("oauth.client_credentials") {
		t.Fatal("no oauth.client_credentials audit event")
	}

	// Supervision: the supervisor loses the agent's role, the agent is suspended at once.
	if err := p.db.UpdateMembership(ctx, p.org, p.user.ID, authz.Membership{Role: authz.RoleViewer}); err != nil {
		t.Fatal(err)
	}
	if code, m := p.token(t, cc(nil)); code != 400 || m["error"] != "unauthorized_client" {
		t.Fatalf("suspended agent = %d %v", code, m)
	}
	if code, _ := p.call(t, "/mcp", tok); code != http.StatusUnauthorized {
		t.Fatalf("token of a suspended agent = %d", code)
	}
	if err := p.db.UpdateMembership(ctx, p.org, p.user.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	if code, _ := p.call(t, "/mcp", tok); code != http.StatusOK {
		t.Fatalf("token after the supervision is back = %d", code)
	}

	// Allowed networks: the test client calls from loopback.
	cidrs := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	if _, err := p.svc.UpdateServiceAccount(ctx, system, p.org, sa.ID, iam.ServiceAccountPatch{AllowedCIDRs: &cidrs}); err != nil {
		t.Fatal(err)
	}
	if code, m := p.token(t, cc(nil)); code != 400 || m["error"] != "unauthorized_client" {
		t.Fatalf("outside the allowed networks = %d %v", code, m)
	}
	if code, _ := p.call(t, "/mcp", tok); code != http.StatusUnauthorized {
		t.Fatalf("token outside the allowed networks = %d", code)
	}
	cidrs = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	if _, err := p.svc.UpdateServiceAccount(ctx, system, p.org, sa.ID, iam.ServiceAccountPatch{AllowedCIDRs: &cidrs}); err != nil {
		t.Fatal(err)
	}
	if code, m := p.token(t, cc(nil)); code != 200 {
		t.Fatalf("inside the allowed networks = %d %v", code, m)
	}

	// Restrictions changed on the client apply to its live tokens.
	if _, err := p.svc.SetTokenRestrictions(ctx, system, cl, authz.Restrictions{WriteMode: authz.WriteRead, MaxRangeDays: 7}); err != nil {
		t.Fatal(err)
	}
	if code, who := p.call(t, "/mcp", tok); code != 200 || who["write_mode"] != string(authz.WriteRead) || who["max_range_days"] != float64(7) {
		t.Fatalf("restrictions after a change = %d %v", code, who)
	}

	// Rotation: the old secret and the tokens issued with it stop working.
	newSecret, cl2, err := p.svc.RotateAgentClient(ctx, system, cl, nil)
	if err != nil || newSecret == "" || newSecret == secret || cl2.OAuthClientID != cl.OAuthClientID {
		t.Fatalf("rotate = %q %+v %v", newSecret, cl2, err)
	}
	if code, _ := p.token(t, cc(nil)); code != 401 {
		t.Fatalf("old secret after rotation = %d", code)
	}
	if code, _ := p.call(t, "/mcp", tok); code != http.StatusUnauthorized {
		t.Fatalf("token issued before the rotation = %d", code)
	}
	code, m = p.token(t, cc(url.Values{"client_secret": {newSecret}}))
	if code != 200 {
		t.Fatalf("new secret = %d %v", code, m)
	}
	tok = m["access_token"].(string)

	// Revocation ends the client and every token at once.
	if err := p.svc.RevokeToken(ctx, p.org, cl.ID); err != nil {
		t.Fatal(err)
	}
	if code, m := p.token(t, cc(url.Values{"client_secret": {newSecret}})); code != 401 || m["error"] != "invalid_client" {
		t.Fatalf("revoked client = %d %v", code, m)
	}
	if code, _ := p.call(t, "/mcp", tok); code != http.StatusUnauthorized {
		t.Fatalf("token of a revoked client = %d", code)
	}

	// private_key_jwt with the keys stored on the client.
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	jwks, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, KeyID: "a1", Algorithm: "ES256"}}})
	none, kc, err := p.svc.CreateServiceToken(ctx, system, sa.ID, iam.TokenRequest{OrgID: p.org, Name: "hermes keys",
		Scopes: []authz.Permission{authz.StatsRead}, OAuthClient: true, ClientJWKS: jwks})
	if err != nil || none != "" {
		t.Fatalf("key client = %q %v", none, err)
	}
	a := p.clientAssertion(t, k, "a1", kc.OAuthClientID, nil)
	f := url.Values{"grant_type": {"client_credentials"}, "client_assertion_type": {oauth.AssertionType}, "client_assertion": {a}}
	if code, m := p.token(t, f); code != 200 || m["scope"] != "stats:read" {
		t.Fatalf("private_key_jwt = %d %v", code, m)
	}
	if code, m := p.token(t, f); code != 401 || !strings.Contains(fmt.Sprint(m["error_description"]), "jti") {
		t.Fatalf("replayed assertion = %d %v", code, m)
	}
	f.Set("client_assertion", p.clientAssertion(t, k, "a1", kc.OAuthClientID, map[string]any{"aud": p.base + "/oauth/token"}))
	if code, _ := p.token(t, f); code != 401 {
		t.Fatalf("assertion for the token endpoint = %d", code)
	}
}

// idjag is an ID-JAG of the test IdP; override replaces claims (nil deletes one).
func (p *p4) idjag(t *testing.T, sub string, override map[string]any) string {
	now := time.Now()
	c := map[string]any{"iss": p.idp, "sub": sub, "aud": p.base, "client_id": p.client, "jti": rand.Text(), "iat": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(), "resource": p.base + "/mcp", "scope": "stats:read visits:read config:write"}
	for k, v := range override {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return sign(t, jose.RS256, p.idpKey, "r1", sso.IDJAGType, c)
}

// TestIDJAG: Enterprise-Managed Authorization end to end: the org trusts its IdP, a confidential client exchanges an
// ID-JAG for an /mcp token of the member, with the scopes their role and the org's ceiling allow.
func TestIDJAG(t *testing.T) {
	p := setupP4(t)
	ctx := p.ctx
	bob, err := p.svc.CreateUser(ctx, iam.NewUser{Email: "bob@example.com", Verified: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.svc.AddMember(ctx, authz.Principal{Kind: authz.KindSystem}, p.org, bob.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.db.RecordSSOLogin(ctx, sso.LoginWrite{ConnectionID: p.conn.ID, OrgID: p.org, Subject: "bob-sub", UserID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	exchange := func(assertion string, extra url.Values) (int, map[string]any) {
		f := url.Values{"grant_type": {oauth.GrantJWTBearer}, "assertion": {assertion}, "client_id": {p.client},
			"client_assertion_type": {oauth.AssertionType}, "client_assertion": {p.clientAssertion(t, p.clientKey, "c1", p.client, nil)}}
		for k, v := range extra {
			f[k] = v
		}
		return p.token(t, f)
	}

	// The default ceiling [stats:read] leaves only stats:read of what the ID-JAG asks.
	first := p.idjag(t, "bob-sub", nil)
	code, m := exchange(first, nil)
	if code != http.StatusOK || m["scope"] != "stats:read" || m["refresh_token"] != nil {
		t.Fatalf("exchange = %d %v", code, m)
	}
	// An ID-JAG is single use: its issuer and jti are remembered until it expires.
	if code, m := exchange(first, nil); code != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("replayed ID-JAG = %d %v", code, m)
	}
	if e := p.audit.last("oauth.id_jag_refused"); e.Details["reason"] != "replay" || e.ActorID != bob.ID {
		t.Fatalf("replay audit = %+v", e)
	}
	code, who := p.call(t, "/mcp", m["access_token"].(string))
	if code != 200 || who["kind"] != float64(authz.KindUser) || who["user"] != float64(bob.ID) || scopesOf(who) != "stats:read" {
		t.Fatalf("/mcp with the ID-JAG token = %d %v", code, who)
	}
	if code, _ := p.call(t, "/api/v1/me", m["access_token"].(string)); code != http.StatusUnauthorized {
		t.Fatalf("ID-JAG token on /api/v1 = %d", code)
	}
	if !p.audit.has("oauth.id_jag_exchanged") {
		t.Fatal("no oauth.id_jag_exchanged audit event")
	}
	// A wider ceiling: config:write too (an analyst holds it), visits:read still not (no visitor data add-on).
	pol, err := p.db.OrgPolicy(ctx, p.org)
	if err != nil {
		t.Fatal(err)
	}
	pol.MCPScopeCeiling = []authz.Permission{authz.StatsRead, authz.VisitsRead, authz.ConfigWrite}
	if err := p.db.UpdateOrgPolicy(ctx, p.org, pol, 0); err != nil {
		t.Fatal(err)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", nil), nil); code != 200 || m["scope"] != "stats:read config:write" {
		t.Fatalf("wider ceiling = %d %v", code, m)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", nil), url.Values{"resource": {p.base + "/mcp/readonly"}}); code != 400 || m["error"] != "invalid_target" {
		t.Fatalf("a resource the ID-JAG does not name = %d %v", code, m)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", map[string]any{"resource": nil}), url.Values{"resource": {p.base + "/mcp/readonly"}}); code != 200 {
		t.Fatalf("readonly = %d %v", code, m)
	} else if _, who := p.call(t, "/mcp", m["access_token"].(string)); who["write_mode"] != string(authz.WriteRead) {
		t.Fatalf("readonly token = %v", who)
	}

	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, c := range map[string]struct {
		assertion string
		extra     url.Values
		code      int
		error     string
	}{
		"wrong issuer":    {p.idjag(t, "bob-sub", map[string]any{"iss": "https://evil.example"}), nil, 400, "invalid_grant"},
		"wrong audience":  {p.idjag(t, "bob-sub", map[string]any{"aud": "https://other.example"}), nil, 400, "invalid_grant"},
		"wrong signature": {sign(t, jose.RS256, other, "r1", sso.IDJAGType, map[string]any{"iss": p.idp, "sub": "bob-sub", "aud": p.base}), nil, 400, "invalid_grant"},
		"wrong typ":       {sign(t, jose.RS256, p.idpKey, "r1", "JWT", map[string]any{"iss": p.idp, "sub": "bob-sub", "aud": p.base}), nil, 400, "invalid_grant"},
		"unknown subject": {p.idjag(t, "stranger", nil), nil, 400, "invalid_grant"},
		"other client":    {p.idjag(t, "bob-sub", map[string]any{"client_id": "https://someone.example/c.json"}), nil, 400, "invalid_grant"},
		"api resource":    {p.idjag(t, "bob-sub", map[string]any{"resource": p.base + "/api/v1"}), nil, 400, "invalid_target"},
		"wider scope":     {p.idjag(t, "bob-sub", nil), url.Values{"scope": {"stats:read dashboards:write"}}, 400, "invalid_scope"},
		"no client auth":  {p.idjag(t, "bob-sub", nil), url.Values{"client_assertion": nil, "client_assertion_type": nil}, 401, "invalid_client"},
		"public client": {p.idjag(t, "bob-sub", nil), url.Values{"client_id": {strings.Replace(p.client, "enterprise", "client", 1)},
			"client_assertion": nil, "client_assertion_type": nil}, 401, "invalid_client"},
	} {
		if code, m := exchange(c.assertion, c.extra); code != c.code || m["error"] != c.error {
			t.Errorf("%s = %d %v, want %d %s", name, code, m, c.code, c.error)
		}
	}

	// The org's setting: off, the IdP is not trusted.
	s, err := p.sso.Save(ctx, p.user.ID, p.org, sso.Input{Issuer: p.idp, ClientID: "adnek", Enabled: true, DefaultRole: authz.RoleViewer})
	if err != nil || s.Connection.IDJAG {
		t.Fatalf("turn ID-JAG off: %v", err)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", nil), nil); code != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("setting off = %d %v", code, m)
	}
	if _, err := p.sso.Save(ctx, p.user.ID, p.org, sso.Input{Issuer: p.idp, ClientID: "adnek", Enabled: true, DefaultRole: authz.RoleViewer, IDJAG: true}); err != nil {
		t.Fatal(err)
	}

	// The member leaves the org: the link stays, the grant does not.
	code, m = exchange(p.idjag(t, "bob-sub", nil), nil)
	if code != 200 {
		t.Fatalf("before removal = %d %v", code, m)
	}
	live := m["access_token"].(string)
	if _, err := p.svc.RemoveMember(ctx, authz.Principal{Kind: authz.KindSystem}, p.org, bob.ID, iam.Removal{}); err != nil {
		t.Fatal(err)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", nil), nil); code != 400 || m["error"] != "access_denied" {
		t.Fatalf("removed member = %d %v", code, m)
	}
	if code, _ := p.call(t, "/mcp", live); code != http.StatusUnauthorized {
		t.Fatalf("token of a removed member = %d", code)
	}
}

// TestIDJAGTwoStepAndSignIn: refusals after the ID-JAG is verified are audited as oauth.id_jag_refused with the real
// reason (mfa_required, not role); the IdP's amr counts as two-step verification under the connection's trust, in the
// grant's org only; an exchange is an SSO sign-in of the member (last_login_at), a refused one is not; failed client
// authentication is audited, rate-limited and without the assertion.
func TestIDJAGTwoStepAndSignIn(t *testing.T) {
	p := setupP4(t)
	ctx := p.ctx
	bob, err := p.svc.CreateUser(ctx, iam.NewUser{Email: "bob@example.com", Verified: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.svc.AddMember(ctx, authz.Principal{Kind: authz.KindSystem}, p.org, bob.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.db.RecordSSOLogin(ctx, sso.LoginWrite{ConnectionID: p.conn.ID, OrgID: p.org, Subject: "bob-sub", UserID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	lastLogin := func() time.Time {
		var at time.Time
		if err := p.db.Pool.QueryRow(ctx, `SELECT last_login_at FROM user_identities WHERE subject = 'bob-sub'`).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if _, err := p.db.Pool.Exec(ctx, `UPDATE user_identities SET last_login_at = now() - interval '10 days' WHERE subject = 'bob-sub'`); err != nil {
		t.Fatal(err)
	}
	pol, err := p.db.OrgPolicy(ctx, p.org)
	if err != nil {
		t.Fatal(err)
	}
	pol.MFARequired = true
	if err := p.db.UpdateOrgPolicy(ctx, p.org, pol, 0); err != nil {
		t.Fatal(err)
	}
	exchange := func(assertion string, extra url.Values) (int, map[string]any) {
		f := url.Values{"grant_type": {oauth.GrantJWTBearer}, "assertion": {assertion}, "client_id": {p.client},
			"client_assertion_type": {oauth.AssertionType}, "client_assertion": {p.clientAssertion(t, p.clientKey, "c1", p.client, nil)}}
		for k, v := range extra {
			f[k] = v
		}
		return p.token(t, f)
	}

	// Bob has no second factor and the IdP asserts none: mfa_required, said as such and audited as a refusal.
	code, m := exchange(p.idjag(t, "bob-sub", map[string]any{"amr": []string{"pwd"}}), nil)
	if code != 400 || m["error"] != "access_denied" || !strings.Contains(m["error_description"].(string), "mfa_required") {
		t.Fatalf("without two-step = %d %v", code, m)
	}
	if e := p.audit.last("oauth.id_jag_refused"); e.OrgID != p.org || e.ActorID != bob.ID || e.Details["reason"] != "mfa_required" {
		t.Fatalf("refusal audit = %+v", e)
	}
	if p.audit.has("oauth.id_jag_exchanged") {
		t.Fatal("a refusal was audited as oauth.id_jag_exchanged")
	}
	if time.Since(lastLogin()) < 24*time.Hour {
		t.Fatal("a refused exchange counted as a sign-in")
	}

	// The IdP's amr says mfa (evidence mode): AAL 2 in this org, and the exchange is a sign-in.
	code, m = exchange(p.idjag(t, "bob-sub", map[string]any{"amr": []string{"pwd", "mfa"}}), nil)
	if code != 200 {
		t.Fatalf("with two-step = %d %v", code, m)
	}
	if _, who := p.call(t, "/mcp", m["access_token"].(string)); who["aal"] != float64(2) || who["mfa_org"] != float64(p.org) {
		t.Fatalf("token principal = %v", who)
	}
	if e := p.audit.last("oauth.id_jag_exchanged"); e.Details["aal"] != uint8(2) || e.Details["mfa"] != "amr:mfa" {
		t.Fatalf("exchange audit = %+v", e.Details)
	}
	if time.Since(lastLogin()) > time.Minute {
		t.Fatalf("the exchange did not count as an SSO sign-in: %v", lastLogin())
	}

	// require: an ID-JAG without the evidence is refused outright.
	if _, err := p.sso.Save(ctx, p.user.ID, p.org, sso.Input{Issuer: p.idp, ClientID: "adnek", Enabled: true, DefaultRole: authz.RoleViewer,
		IDJAG: true, MFATrust: sso.MFARequire}); err != nil {
		t.Fatal(err)
	}
	if code, m := exchange(p.idjag(t, "bob-sub", nil), nil); code != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("require without evidence = %d %v", code, m)
	}
	if e := p.audit.last("oauth.id_jag_refused"); e.Details["reason"] != "invalid_grant" {
		t.Fatalf("invalid ID-JAG audit = %+v", e.Details)
	}

	// Failed client authentication: audited without the assertion, at most clientAuthAuditPerMinute per address.
	count := func() int {
		p.audit.mu.Lock()
		defer p.audit.mu.Unlock()
		n := 0
		for _, e := range p.audit.events {
			if e.Action == "oauth.id_jag_refused" && e.Details["reason"] == "invalid_client" {
				n++
			}
		}
		return n
	}
	for range 8 {
		bad := p.clientAssertion(t, p.clientKey, "c1", p.client, map[string]any{"aud": "https://evil.example"})
		if code, m := exchange(p.idjag(t, "bob-sub", nil), url.Values{"client_assertion": {bad}}); code != 401 || m["error"] != "invalid_client" {
			t.Fatalf("bad client assertion = %d %v", code, m)
		}
	}
	if n := count(); n != 5 {
		t.Fatalf("client authentication failures audited = %d, want 5 (rate-limited)", n)
	}
	e := p.audit.last("oauth.id_jag_refused")
	if e.Details["client_id"] != p.client || e.Details["error"] == "" {
		t.Fatalf("client auth audit = %+v", e.Details)
	}
	for _, v := range e.Details {
		if s, ok := v.(string); ok && strings.Count(s, ".") == 2 && len(s) > 100 {
			t.Fatalf("a JWT in the audit details: %v", e.Details)
		}
	}
}
