//go:build integration

package app

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
)

// testIdP is a minimal OpenID provider: discovery, JWKS and a token endpoint that checks PKCE (internal/sso has
// the thorough unit tests; this one proves the wiring against the running server).
type testIdP struct {
	srv   *httptest.Server
	key   *rsa.PrivateKey
	mu    sync.Mutex
	codes map[string][2]string // code → {S256 challenge, nonce}
	email string
	sub   string
}

func newTestIdP(t *testing.T) *testIdP {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	f := &testIdP{key: k, codes: map[string][2]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k", "alg": "RS256",
			"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		client, _, _ := r.BasicAuth()
		f.mu.Lock()
		c, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || b64(sum[:]) != c[0] {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		enc := func(v any) string { b, _ := json.Marshal(v); return b64(b) }
		in := enc(map[string]string{"alg": "RS256", "kid": "k"}) + "." + enc(map[string]any{"iss": f.srv.URL, "aud": client, "sub": f.sub,
			"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": c[1], "email": f.email, "email_verified": true})
		h := sha256.Sum256([]byte(in))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, h[:])
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": in + "." + b64(sig)})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ssoLogin runs start → IdP → callback as the browser and returns the new session cookie.
func (s *stack) ssoLogin(idp *testIdP, email, sub string) string {
	s.t.Helper()
	idp.email, idp.sub = email, sub
	res, err := noRedirect.Get(s.base + "/api/v1/auth/sso/start?email=" + url.QueryEscape(email))
	if err != nil {
		s.t.Fatal(err)
	}
	res.Body.Close()
	var state *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "__Host-adnek_sso" {
			state = c
		}
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusFound || state == nil || !strings.HasPrefix(loc.String(), idp.srv.URL) {
		s.t.Fatalf("start = %d %s", res.StatusCode, loc)
	}
	q := loc.Query()
	code := fmt.Sprint(time.Now().UnixNano())
	idp.mu.Lock()
	idp.codes[code] = [2]string{q.Get("code_challenge"), q.Get("nonce")}
	idp.mu.Unlock()
	req, _ := http.NewRequest(http.MethodGet, s.base+"/api/v1/auth/sso/callback?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), nil)
	req.AddCookie(state)
	res, err = noRedirect.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	res.Body.Close()
	m := cookieRE.FindStringSubmatch(strings.Join(res.Header.Values("Set-Cookie"), "\n"))
	if res.Header.Get("Location") != "/" || m == nil {
		s.t.Fatalf("callback = %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	return m[1]
}

// TestSSOEndToEnd: an owner configures OIDC and a verified domain, a new user signs in through the IdP (JIT), then
// "SSO required" sends password sessions of domain members to SSO while owners keep their password (break-glass).
func TestSSOEndToEnd(t *testing.T) {
	t.Setenv("ADNEK_SSO_PRIVATE_ISSUERS", "true")        // http issuer
	testSSOAllow = func(netip.Addr) bool { return true } // the test IdP listens on 127.0.0.1 (loopback stays blocked)
	t.Cleanup(func() { testSSOAllow = nil })
	s := startStack(t)
	idp := newTestIdP(t)
	tok, _ := s.svc.SetupToken(s.ctx)
	r := s.must(http.StatusCreated, s.do(cred{}, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": tok, "email": "owner@corp.example",
		"password": pw, "org_name": "Corp", "site_name": "Web", "domain": "corp.example", "timezone": "UTC"}))
	org, site := uint32(r.body["org_ids"].([]any)[0].(float64)), r.num("site_id")
	owner := cred{cookie: s.login("owner@corp.example")}
	ssoPath := fmt.Sprintf("/api/v1/orgs/%d/sso", org)

	conn := map[string]any{"issuer": idp.srv.URL, "client_id": "adnek", "client_secret": "s3cret", "jit_enabled": true,
		"default_role": "analyst", "enabled": true, "required": false}
	got := s.must(http.StatusOK, s.do(owner, http.MethodPut, ssoPath, conn))
	if c := got.body["connection"].(map[string]any); c["client_secret_set"] != true || strings.Contains(got.raw, "s3cret") ||
		!strings.HasSuffix(got.str("callback_url"), "/api/v1/auth/sso/callback") {
		t.Fatalf("saved = %s", got.raw)
	}
	if r := s.must(http.StatusOK, s.do(owner, http.MethodPost, ssoPath+"/test", map[string]any{"issuer": idp.srv.URL})); r.body["ok"] != true {
		t.Errorf("test = %s", r.raw)
	}
	d := s.must(http.StatusCreated, s.do(owner, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/domains", org), map[string]any{"domain": "Corp.Example"}))
	if d.str("record_name") != "_adnek-challenge.corp.example" || !strings.HasPrefix(d.str("record_value"), "adnek-verification=") {
		t.Fatalf("domain = %s", d.raw)
	}
	// No DNS in the test: the record is not found (422); then the domain is marked verified directly.
	s.must(http.StatusUnprocessableEntity, s.do(owner, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/domains/corp.example/verify", org), nil))
	// Requiring SSO needs a verified domain.
	conn["required"] = true
	s.must(http.StatusUnprocessableEntity, s.do(owner, http.MethodPut, ssoPath, conn))
	s.exec(`UPDATE org_domains SET verified_at = now() WHERE domain = 'corp.example'`)

	// JIT: a new user from the IdP gets an account and the default role.
	ana := cred{cookie: s.ssoLogin(idp, "ana@corp.example", "sub-ana")}
	me := s.must(http.StatusOK, s.do(ana, http.MethodGet, "/api/v1/me", nil))
	if u := me.body["user"].(map[string]any); u["auth_method"] != "sso" || u["email_verified"] != true {
		t.Errorf("me = %s", me.raw)
	}
	if o := me.body["orgs"].([]any)[0].(map[string]any); o["role"] != "analyst" || o["sso_required"] != false {
		t.Errorf("membership = %v", o)
	}

	// SSO required: the password session of a domain member must go through SSO; owners and SSO sessions pass.
	s.must(http.StatusOK, s.do(owner, http.MethodPut, ssoPath, conn))
	s.member("bob@corp.example", org, authz.RoleViewer)
	bob := cred{cookie: s.login("bob@corp.example")}
	sitePath := fmt.Sprintf("/api/v1/sites/%d", site)
	if r := s.do(bob, http.MethodGet, sitePath, nil); r.code != http.StatusUnauthorized || r.str("type") != "sso_required" || r.str("method") != "sso" {
		t.Errorf("password session under SSO required = %d %s", r.code, r.raw)
	}
	if o := s.must(http.StatusOK, s.do(bob, http.MethodGet, "/api/v1/me", nil)).body["orgs"].([]any)[0].(map[string]any); o["sso_required"] != true {
		t.Errorf("bob's org = %v", o)
	}
	s.must(http.StatusOK, s.do(ana, http.MethodGet, sitePath, nil))
	s.must(http.StatusOK, s.do(owner, http.MethodGet, sitePath, nil))
	bobSSO := cred{cookie: s.ssoLogin(idp, "bob@corp.example", "sub-bob")} // linked by the verified domain
	s.must(http.StatusOK, s.do(bobSSO, http.MethodGet, sitePath, nil))

	// The last verified domain stays while SSO is required; deleting the connection lifts the requirement.
	s.must(http.StatusUnprocessableEntity, s.do(owner, http.MethodDelete, fmt.Sprintf("/api/v1/orgs/%d/domains/corp.example", org), nil))
	s.must(http.StatusNoContent, s.do(owner, http.MethodDelete, ssoPath, nil))
	s.must(http.StatusOK, s.do(bob, http.MethodGet, sitePath, nil))

	evs := s.must(http.StatusOK, s.do(owner, http.MethodGet, fmt.Sprintf("/api/v1/orgs/%d/audit-events?limit=100", org), nil)).body["events"].([]any)
	seen := map[string]bool{}
	for _, e := range evs {
		seen[e.(map[string]any)["action"].(string)] = true
	}
	for _, a := range []string{"sso.connection_saved", "sso.connection_tested", "domain.added", "domain.verified", "sso.login", "member.joined", "sso.connection_deleted"} {
		if !seen[a] {
			t.Errorf("audit misses %s (have %v)", a, seen)
		}
	}
}
