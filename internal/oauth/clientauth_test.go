package oauth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sso"
)

const testBase = "https://adnek.test"

// testKey is an EC key with its public JWK Set (kid k1).
func testKey(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, KeyID: "k1", Algorithm: "ES256", Use: "sig"}}})
	return k, b
}

// assertion signs a client assertion for clientID with claims overriding the defaults (nil deletes one).
func assertion(t *testing.T, k *ecdsa.PrivateKey, clientID string, claims map[string]any) string {
	t.Helper()
	now := time.Now()
	c := map[string]any{"iss": clientID, "sub": clientID, "aud": testBase, "exp": now.Add(5 * time.Minute).Unix(),
		"iat": now.Unix(), "jti": rand.Text()}
	for key, v := range claims {
		if v == nil {
			delete(c, key)
		} else {
			c[key] = v
		}
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: k}, (&jose.SignerOptions{}).WithHeader("kid", "k1"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	jws, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}

func form(clientAssertion string) url.Values {
	return url.Values{"client_assertion_type": {AssertionType}, "client_assertion": {clientAssertion}}
}

// TestVerifyAssertion covers private_key_jwt: audience, lifetime, jti replay, issuer, keys.
func TestVerifyAssertion(t *testing.T) {
	s, err := New(Config{BaseURL: testBase}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	k, raw := testKey(t)
	keys, err := iam.ParsePublicJWKS(raw)
	if err != nil {
		t.Fatal(err)
	}
	const id = "adkc_TESTCLIENT234567ABCDEFGH"
	if err := s.verifyAssertion(form(assertion(t, k, id, nil)), id, keys); err != nil {
		t.Fatalf("valid assertion: %v", err)
	}
	if err := s.verifyAssertion(form(assertion(t, k, id, map[string]any{"aud": []string{"x", testBase}})), id, keys); err != nil {
		t.Fatalf("aud list with the issuer: %v", err)
	}
	other, _ := testKey(t)
	replayed := assertion(t, k, id, map[string]any{"jti": "same"})
	if err := s.verifyAssertion(form(replayed), id, keys); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]url.Values{
		"token endpoint as aud": form(assertion(t, k, id, map[string]any{"aud": testBase + "/oauth/token"})),
		"expired":               form(assertion(t, k, id, map[string]any{"exp": time.Now().Add(-time.Second).Unix()})),
		"without exp":           form(assertion(t, k, id, map[string]any{"exp": nil})),
		"exp too far":           form(assertion(t, k, id, map[string]any{"exp": time.Now().Add(2 * time.Hour).Unix()})),
		"not yet valid":         form(assertion(t, k, id, map[string]any{"nbf": time.Now().Add(10 * time.Minute).Unix()})),
		"without jti":           form(assertion(t, k, id, map[string]any{"jti": nil})),
		"replayed jti":          form(replayed),
		"other issuer":          form(assertion(t, k, id, map[string]any{"iss": "adkc_OTHER"})),
		"other subject":         form(assertion(t, k, id, map[string]any{"sub": "adkc_OTHER"})),
		"other key":             form(assertion(t, other, id, nil)),
		"wrong type":            {"client_assertion_type": {"urn:other"}, "client_assertion": {assertion(t, k, id, nil)}},
		"garbage":               form("a.b.c"),
	} {
		if err := s.verifyAssertion(f, id, keys); !errors.Is(err, errAssertion) {
			t.Errorf("%s: err = %v, want errAssertion", name, err)
		}
	}
}

func TestParsePublicJWKS(t *testing.T) {
	k, pub := testKey(t)
	if _, err := iam.ParsePublicJWKS(pub); err != nil {
		t.Fatal(err)
	}
	priv, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: k, KeyID: "k1"}}})
	for name, raw := range map[string]string{"private key": string(priv), "empty": `{"keys":[]}`, "not json": `x`,
		"encryption key": strings.Replace(string(pub), `"use":"sig"`, `"use":"enc"`, 1)} {
		if _, err := iam.ParsePublicJWKS([]byte(raw)); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// fakeAgents is one agent client (id 9 of org 1) whose state the test changes.
type fakeAgents struct {
	client iam.Token
	err    error // AgentClientPrincipal's answer
}

func (f *fakeAgents) AgentClient(_ context.Context, id string) (iam.Token, error) {
	if id != f.client.OAuthClientID {
		return iam.Token{}, iam.ErrNotFound
	}
	return f.client, nil
}

func (f *fakeAgents) AgentClientPrincipal(ctx context.Context, org uint32, id int64) (authz.Principal, iam.Token, error) {
	if org != f.client.OrgID || id != f.client.ID {
		return authz.Principal{}, iam.Token{}, iam.ErrUnauthenticated
	}
	if f.err != nil {
		return authz.Principal{}, iam.Token{}, f.err
	}
	p := authz.Principal{Kind: authz.KindServiceAccount, OrgID: org, Cred: authz.Credential{Type: authz.CredServiceToken, ID: id,
		Scopes: f.client.Scopes, Restrictions: authz.Restrictions{WriteMode: authz.WritePropose}},
		Policies: map[uint32]authz.OrgPolicy{org: {MCPEnabled: true}}}
	return p, f.client, nil
}

type fakeIDJAG struct{}

func (fakeIDJAG) VerifyIDJAG(context.Context, string, string) (sso.IDJAG, error) {
	return sso.IDJAG{}, sso.ErrIDJAG
}

func (fakeIDJAG) RecordIDJAGSignIn(context.Context, sso.IDJAG) error { return nil }

// TestClientCredentials runs the grant over HTTP against a fake agent store: secrets, resources, scopes, the token's
// audience, expiry, rotation and the agent's state.
func TestClientCredentials(t *testing.T) {
	fa := &fakeAgents{client: iam.Token{ID: 9, OrgID: 1, ServiceAccountID: 4, OAuthClientID: "adkc_SECRETCLIENT2345ABCDEFG",
		Hash: iam.HashToken("s3cret"), Agent: true, Scopes: []authz.Permission{authz.StatsRead, authz.ConfigWrite}}}
	s, err := New(Config{BaseURL: testBase, TokenKey: []byte("k")}, Deps{Agents: fa})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.now = func() time.Time { return now }
	mux := http.NewServeMux()
	s.Mount(mux)
	post := func(f url.Values, basic ...string) (int, map[string]any) {
		r := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if len(basic) == 2 {
			r.SetBasicAuth(basic[0], basic[1])
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m
	}
	cc := func(extra url.Values) url.Values {
		f := url.Values{"grant_type": {GrantClientCredentials}, "client_id": {fa.client.OAuthClientID}, "client_secret": {"s3cret"}}
		for k, v := range extra {
			f[k] = v
		}
		return f
	}
	code, m := post(cc(url.Values{"resource": {testBase + "/mcp"}}))
	if code != http.StatusOK || m["token_type"] != "Bearer" || m["expires_in"] != float64(900) || m["refresh_token"] != nil ||
		m["scope"] != "stats:read config:write" {
		t.Fatalf("client_credentials = %d %v", code, m)
	}
	tok := m["access_token"].(string)
	p, err := s.VerifyToken(t.Context(), tok, s.MCPResource())
	if err != nil || p.Kind != authz.KindServiceAccount || p.Cred.ID != 9 || p.Cred.Restrictions.WriteMode != authz.WritePropose ||
		!slices.Equal(p.Cred.Scopes, []authz.Permission{authz.StatsRead, authz.ConfigWrite}) {
		t.Fatalf("verify = %+v, %v", p, err)
	}
	if _, err := s.VerifyToken(t.Context(), tok, s.APIResource()); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Fatalf("an agent token at /api/v1: %v", err)
	}
	if _, err := s.VerifyToken(t.Context(), tok[:len(tok)-2]+"xx", s.MCPResource()); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Fatalf("tampered token: %v", err)
	}

	// Basic authentication, /mcp/readonly and a narrower scope.
	code, m = post(url.Values{"grant_type": {GrantClientCredentials}, "resource": {testBase + "/mcp/readonly"}, "scope": {"stats:read"}},
		fa.client.OAuthClientID, "s3cret")
	if code != http.StatusOK || m["scope"] != "stats:read" {
		t.Fatalf("basic + readonly = %d %v", code, m)
	}
	p, err = s.VerifyToken(t.Context(), m["access_token"].(string), s.MCPResource())
	if err != nil || p.Cred.Restrictions.WriteMode != authz.WriteRead || !slices.Equal(p.Cred.Scopes, []authz.Permission{authz.StatsRead}) {
		t.Fatalf("readonly token = %+v, %v", p.Cred, err)
	}

	for name, c := range map[string]struct {
		f     url.Values
		code  int
		error string
	}{
		"wrong secret":    {cc(url.Values{"client_secret": {"nope"}}), 401, "invalid_client"},
		"no secret":       {cc(url.Values{"client_secret": nil}), 401, "invalid_client"},
		"unknown client":  {cc(url.Values{"client_id": {"adkc_UNKNOWN"}}), 401, "invalid_client"},
		"not an agent":    {cc(url.Values{"client_id": {"https://app.example/meta.json"}}), 401, "invalid_client"},
		"api resource":    {cc(url.Values{"resource": {testBase + "/api/v1"}}), 400, "invalid_target"},
		"other resource":  {cc(url.Values{"resource": {"https://evil.example/mcp"}}), 400, "invalid_target"},
		"wider scope":     {cc(url.Values{"scope": {"visits:read"}}), 400, "invalid_scope"},
		"assertion first": {cc(url.Values{"client_assertion_type": {AssertionType}, "client_assertion": {"x.y.z"}}), 401, "invalid_client"},
	} {
		if code, m := post(c.f); code != c.code || m["error"] != c.error {
			t.Errorf("%s = %d %v, want %d %s", name, code, m, c.code, c.error)
		}
	}

	// The agent's state, as AgentClientPrincipal reports it.
	for err, want := range map[error]string{iam.ErrAgentUnsupervised: "unauthorized_client", iam.ErrNetworkNotAllowed: "unauthorized_client",
		iam.ErrUnauthenticated: "invalid_client"} {
		fa.err = err
		if code, m := post(cc(nil)); m["error"] != want {
			t.Errorf("%v = %d %v, want %s", err, code, m, want)
		}
		if _, verr := s.VerifyToken(t.Context(), tok, s.MCPResource()); !errors.Is(verr, err) {
			t.Errorf("token of a client in state %v: %v", err, verr)
		}
	}
	fa.err = nil

	// Rotation ends the tokens issued before; expiry ends every token.
	fa.client.Hash = iam.HashToken("new")
	if _, err := s.VerifyToken(t.Context(), tok, s.MCPResource()); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Fatalf("token after rotation: %v", err)
	}
	code, m = post(cc(url.Values{"client_secret": {"new"}}))
	if code != http.StatusOK {
		t.Fatalf("rotated secret = %d %v", code, m)
	}
	now = now.Add(AgentTokenTTL)
	if _, err := s.VerifyToken(t.Context(), m["access_token"].(string), s.MCPResource()); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Fatalf("expired token: %v", err)
	}

	// private_key_jwt for a client with keys.
	now = time.Now()
	k, jwks := testKey(t)
	fa.client.ClientJWKS = jwks
	id := fa.client.OAuthClientID
	f := form(assertion(t, k, id, nil))
	f.Set("grant_type", GrantClientCredentials)
	if code, m := post(f); code != http.StatusOK {
		t.Fatalf("private_key_jwt = %d %v", code, m)
	}
	if code, m := post(cc(url.Values{"client_secret": {"new"}})); code != 401 || m["error"] != "invalid_client" {
		t.Fatalf("secret for a key client = %d %v", code, m)
	}
}

func TestMetadataGrants(t *testing.T) {
	get := func(s *Server) map[string]any {
		rec := httptest.NewRecorder()
		s.handleASMetadata(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}
	strs := func(v any) []string {
		var out []string
		for _, x := range v.([]any) {
			out = append(out, x.(string))
		}
		return out
	}
	s, _ := New(Config{BaseURL: testBase}, Deps{})
	m := get(s)
	if g := strs(m["grant_types_supported"]); !slices.Equal(g, []string{"authorization_code", "refresh_token"}) ||
		m["authorization_grant_profiles_supported"] != nil || !slices.Contains(strs(m["token_endpoint_auth_methods_supported"]), "private_key_jwt") {
		t.Fatalf("plain metadata = %v", m)
	}
	s, _ = New(Config{BaseURL: testBase, TokenKey: []byte("k")}, Deps{Agents: &fakeAgents{}, IDJAG: fakeIDJAG{}})
	m = get(s)
	if g := strs(m["grant_types_supported"]); !slices.Contains(g, GrantClientCredentials) || !slices.Contains(g, GrantJWTBearer) ||
		!slices.Equal(strs(m["authorization_grant_profiles_supported"]), []string{"urn:ietf:params:oauth:grant-profile:id-jag"}) ||
		!slices.Contains(strs(m["token_endpoint_auth_methods_supported"]), "client_secret_basic") ||
		!slices.Contains(strs(m["token_endpoint_auth_signing_alg_values_supported"]), "ES256") {
		t.Fatalf("metadata with agents and ID-JAG = %v", m)
	}
}

func TestIDJAGScopes(t *testing.T) {
	if got := idjagScopes("openid stats:read config:write stats:read mcp:tools offline_access"); !slices.Equal(got,
		[]authz.Permission{authz.StatsRead, authz.ConfigWrite}) {
		t.Errorf("mixed = %v", got)
	}
	if got := idjagScopes(""); !slices.Equal(got, []authz.Permission{DefaultScope}) {
		t.Errorf("no claim = %v", got)
	}
	if got := idjagScopes("openid profile"); got != nil {
		t.Errorf("only foreign scopes = %v", got)
	}
}

// TestConnectReason: the consent screen and the ID-JAG refusal name why mcp:connect was refused, not always "role".
func TestConnectReason(t *testing.T) {
	member := func(pol authz.OrgPolicy) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: 1, AAL: 1, AuthMethod: "token",
			Grants:   authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAnalyst}}},
			Policies: map[uint32]authz.OrgPolicy{1: pol}}
	}
	billing := member(authz.OrgPolicy{})
	billing.Grants.Orgs[1] = authz.Membership{Role: authz.RoleBilling}
	session := member(authz.OrgPolicy{SSORequired: true})
	session.Cred.Type = authz.CredSession
	for name, c := range map[string]struct {
		p    authz.Principal
		want string
	}{
		"mfa":  {member(authz.OrgPolicy{MFARequired: true}), "mfa_required"},
		"sso":  {session, "sso_required"},
		"role": {billing, "role"},
	} {
		d := authz.Decide(c.p, authz.MCPConnect, authz.Org(1))
		if got := connectReason(d); d.Allowed() || got != c.want {
			t.Errorf("%s: reason %q, want %q", name, got, c.want)
		}
	}
}
