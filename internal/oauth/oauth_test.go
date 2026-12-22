package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

func TestPublicIP(t *testing.T) {
	for addr, want := range map[string]bool{
		"93.184.216.34": true, "2606:2800:220:1:248:1893:25c8:1946": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "198.18.0.1": false, "224.0.0.1": false, "255.255.255.255": false,
		"::1": false, "::": false, "fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false, "::ffff:10.0.0.1": false,
		"64:ff9b::a00:1": false, "2002:a00:1::": false,
	} {
		if got := publicIP(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicIP(%s) = %v, want %v", addr, got, want)
		}
	}
}

// TestCIMDFetch covers the SSRF-guarded fetcher (§12.4): private IP, redirect, oversized document, client_id
// mismatch, bad redirect URIs.
func TestCIMDFetch(t *testing.T) {
	var base string
	doc := func(id string, redirects ...string) string {
		return fmt.Sprintf(`{"client_id":%q,"client_name":"Test","logo_uri":"javascript:alert(1)","redirect_uris":["%s"]}`,
			id, strings.Join(redirects, `","`))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=600")
		fmt.Fprint(w, doc(base+"/ok", "https://app.example/cb", "http://127.0.0.1/cb"))
	})
	mux.HandleFunc("/mismatch", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, doc(base+"/other", "https://a.example/cb"))
	})
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, strings.Replace(doc(base+"/big", "https://a.example/cb"), `"Test"`, `"`+strings.Repeat("x", 17<<10)+`"`, 1))
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/ok", http.StatusFound) })
	mux.HandleFunc("/scheme", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, doc(base+"/scheme", "myapp://cb")) })
	mux.HandleFunc("/plainhttp", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, doc(base+"/plainhttp", "http://app.example/cb"))
	})
	mux.HandleFunc("/noname", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"client_id":%q,"redirect_uris":["https://a.example/cb"]}`, base+"/noname")
	})
	ts := httptest.NewTLSServer(mux)
	defer ts.Close()
	base = ts.URL
	tlsCfg := ts.Client().Transport.(*http.Transport).TLSClientConfig
	open := newCIMDClient(func(netip.Addr) bool { return true }, tlsCfg)
	now := time.Now()

	c, err := fetchCIMD(t.Context(), open, base+"/ok", now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "Test" || c.LogoURI != "" || c.Registration != RegCIMD || c.MetadataExpiresAt.Sub(now) != 10*time.Minute {
		t.Errorf("client = %+v", c)
	}
	for path, want := range map[string]string{
		"/mismatch": "does not equal", "/big": "16 KB", "/redirect": "status 302", "/scheme": "redirect_uri",
		"/plainhttp": "redirect_uri", "/noname": "client_name",
	} {
		if _, err := fetchCIMD(t.Context(), open, base+path, now); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", path, err, want)
		}
	}
	// The production guard refuses loopback (the test server's address) after DNS resolution.
	guarded := newCIMDClient(publicIP, tlsCfg)
	if _, err := fetchCIMD(t.Context(), guarded, base+"/ok", now); err == nil || !strings.Contains(err.Error(), "not public") {
		t.Errorf("loopback fetch: err = %v", err)
	}
	local := strings.Replace(base, "127.0.0.1", "localhost", 1)
	if _, err := fetchCIMD(t.Context(), guarded, local+"/ok", now); err == nil {
		t.Error("localhost fetch allowed")
	}
	for id, want := range map[string]bool{
		"https://claude.ai/oauth/client.json": true, "http://claude.ai/client.json": false, "https://claude.ai": false,
		"https://claude.ai/": false, "https://u:p@claude.ai/c": false, "https://claude.ai/a/../c": false, "https://claude.ai/c#f": false,
		"dcr_ABC": false,
	} {
		if isCIMDClientID(id) != want {
			t.Errorf("isCIMDClientID(%q) = %v", id, !want)
		}
	}
}

func TestCacheFor(t *testing.T) {
	for cc, want := range map[string]time.Duration{
		"": 5 * time.Minute, "no-store": 5 * time.Minute, "max-age=60": 5 * time.Minute, "public, max-age=3600": time.Hour,
		"max-age=999999": 24 * time.Hour,
	} {
		if got := cacheFor(cc); got != want {
			t.Errorf("cacheFor(%q) = %v, want %v", cc, got, want)
		}
	}
}

func TestRedirectRules(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://app.example/cb": true, "http://127.0.0.1:8080/cb": true, "http://[::1]/cb": true, "http://localhost:1/cb": true,
		"http://app.example/cb": false, "myapp://cb": false, "https://app.example/cb#x": false, "javascript:alert(1)": false,
		"https://u@app.example/cb": false, "": false,
	} {
		if got := validRedirectURI(raw, true); got != want {
			t.Errorf("validRedirectURI(%q) = %v", raw, got)
		}
	}
	if validRedirectURI("http://127.0.0.1/cb", false) {
		t.Error("loopback allowed for web clients")
	}
	reg := []string{"https://app.example/cb", "http://127.0.0.1:1234/callback", "http://localhost/cb?x=1"}
	for got, want := range map[string]bool{
		"https://app.example/cb":         true,
		"http://127.0.0.1:5555/callback": true, // loopback: any port (OAuth 2.1 §8.4.2)
		"http://127.0.0.1/callback":      true,
		"http://localhost:9/cb?x=1":      true,
		"https://app.example:8443/cb":    false, // exact match for https
		"https://app.example/cb/":        false,
		"http://127.0.0.1:5555/other":    false,
		"http://localhost:5555/callback": false, // host must match exactly
		"http://localhost:9/cb?x=2":      false,
		"http://127.0.0.1:5/callback#f":  false,
	} {
		if matchRedirect(reg, got) != want {
			t.Errorf("matchRedirect(%q) = %v", got, !want)
		}
	}
}

func TestPKCE(t *testing.T) {
	v := strings.Repeat("a1-._~", 8)
	sum := sha256.Sum256([]byte(v))
	ch := base64.RawURLEncoding.EncodeToString(sum[:])
	if !validChallenge(ch) || !verifyPKCE(v, ch) {
		t.Fatal("valid S256 pair rejected")
	}
	if verifyPKCE(v+"x", ch) || verifyPKCE(ch, ch) || verifyPKCE("short", ch) || verifyPKCE(v+"!", ch) {
		t.Error("wrong verifier accepted")
	}
	if validChallenge(v) || validChallenge("") {
		t.Error("plain challenge accepted")
	}
}

func TestParseScope(t *testing.T) {
	got, err := parseScope("  offline_access ", false)
	if err != nil || !slices.Equal(got, []authz.Permission{authz.StatsRead}) {
		t.Errorf("empty scope = %v, %v", got, err)
	}
	got, err = parseScope("stats:read config:write stats:read offline_access", false)
	if err != nil || !slices.Equal(got, []authz.Permission{authz.StatsRead, authz.ConfigWrite}) {
		t.Errorf("scopes = %v, %v", got, err)
	}
	for _, bad := range []string{"members:manage", "ingest:write", "shares:manage", "read:stats", "admin"} {
		for _, mcp := range []bool{false, true} {
			if _, err := parseScope(bad, mcp); err == nil {
				t.Errorf("%s accepted (mcp %v)", bad, mcp)
			}
		}
	}
	// MCP concept §6.5: these only for the /mcp audience.
	for _, s := range []string{"sites:create", "sites:manage", "alerts:write", "members:read", "audit:read"} {
		if _, err := parseScope(s, false); err == nil {
			t.Errorf("%s accepted for /api/v1", s)
		}
		if _, err := parseScope(s, true); err != nil {
			t.Errorf("%s refused for /mcp: %v", s, err)
		}
	}
}

func TestNewBaseURL(t *testing.T) {
	for base, ok := range map[string]bool{
		"https://a.example": true, "http://localhost:8080": true, "http://127.0.0.1:1": true,
		"http://a.example": false, "https://a.example/": false, "https://a.example/x": false, "a.example": false, "": false,
	} {
		if _, err := New(Config{BaseURL: base}, Deps{}); (err == nil) != ok {
			t.Errorf("New(%q) err = %v", base, err)
		}
	}
}

// TestMetadata checks the documents with the go-sdk client validators (issuer equals the base URL, RFC 9728
// resource match), plus the fields MCP clients rely on.
func TestMetadata(t *testing.T) {
	ts := httptest.NewUnstartedServer(nil)
	base := "http://" + ts.Listener.Addr().String()
	s, err := New(Config{BaseURL: base}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Mount(mux)
	mux.Handle("GET /", http.NotFoundHandler()) // the SPA catch-all must not conflict
	ts.Config.Handler = mux
	ts.Start()
	defer ts.Close()
	m, err := oauthex.GetAuthServerMeta(t.Context(), base+"/.well-known/oauth-authorization-server", base, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Issuer != base || m.AuthorizationEndpoint != base+"/oauth/authorize" || m.TokenEndpoint != base+"/oauth/token" ||
		m.RevocationEndpoint != base+"/oauth/revoke" || m.RegistrationEndpoint != "" ||
		!slices.Equal(m.CodeChallengeMethodsSupported, []string{"S256"}) || !m.AuthorizationResponseIssParameterSupported ||
		!m.ClientIDMetadataDocumentSupported || !slices.Equal(m.ResponseTypesSupported, []string{"code"}) ||
		slices.Contains(m.ScopesSupported, "offline_access") {
		t.Errorf("AS metadata = %+v", m)
	}
	for _, sc := range m.ScopesSupported {
		if !authz.OAuthGrantable(authz.Permission(sc)) {
			t.Errorf("scopes_supported lists %s", sc)
		}
	}
	for path, res := range map[string]string{"/mcp": base + "/mcp", "/mcp/readonly": base + "/mcp/readonly", "/api/v1": base + "/api/v1"} {
		prm, err := oauthex.GetProtectedResourceMetadata(t.Context(), base+"/.well-known/oauth-protected-resource"+path, res, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(prm.AuthorizationServers, []string{base}) || !slices.Equal(prm.ScopesSupported, []string{"stats:read"}) {
			t.Errorf("PRM %s = %+v", path, prm)
		}
	}
	if _, err := oauthex.GetProtectedResourceMetadata(t.Context(), base+"/.well-known/oauth-protected-resource", base+"/mcp", nil); err != nil {
		t.Errorf("root PRM must describe /mcp: %v", err)
	}
	if resp, err := http.Post(base+"/oauth/register", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode == http.StatusCreated {
		t.Errorf("register without DCR = %v, %v", resp, err)
	}
	s, _ = New(Config{BaseURL: base, DCR: true}, Deps{})
	rec := httptest.NewRecorder()
	s.handleASMetadata(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(rec.Body.String(), `"registration_endpoint":"`+base+`/oauth/register"`) {
		t.Errorf("DCR metadata = %s", rec.Body)
	}
}

// TestCORS: metadata, token, revoke and register answer preflights for browser-based clients on any origin, without
// credentials; the cookie-authenticated consent endpoints do not.
func TestCORS(t *testing.T) {
	s, err := New(Config{BaseURL: "https://a.example", DCR: true}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Mount(mux)
	serve := func(method, path string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Origin", "https://app.example")
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	for path, method := range map[string]string{
		"/oauth/token": "POST", "/oauth/revoke": "POST", "/oauth/register": "POST",
		"/.well-known/oauth-authorization-server": "GET", "/.well-known/oauth-protected-resource/mcp": "GET",
	} {
		h := serve(http.MethodOptions, path, "").Result().Header
		if h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Access-Control-Allow-Credentials") != "" ||
			!strings.Contains(h.Get("Access-Control-Allow-Methods"), method) ||
			!strings.Contains(h.Get("Access-Control-Allow-Headers"), "Authorization") ||
			!strings.Contains(h.Get("Access-Control-Allow-Headers"), "Content-Type") {
			t.Errorf("preflight %s = %v", path, h)
		}
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/.well-known/oauth-authorization-server", ""},
		{"GET", "/.well-known/oauth-protected-resource", ""},
		{"POST", "/oauth/register", "not json"},
	} {
		rec := serve(c.method, c.path, c.body)
		if rec.Header().Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), "WWW-Authenticate") {
			t.Errorf("%s %s: headers %v", c.method, c.path, rec.Header())
		}
	}
	for _, path := range []string{"/oauth/authorize/decision", "/oauth/authorize/details", "/oauth/authorize"} {
		if rec := serve(http.MethodOptions, path, ""); rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Code < 400 {
			t.Errorf("preflight %s = %d %v (session endpoints must not allow CORS)", path, rec.Code, rec.Header())
		}
	}
}

func TestChallenges(t *testing.T) {
	s, err := New(Config{BaseURL: "https://a.example"}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := oauthex.ParseWWWAuthenticate([]string{s.UnauthorizedChallenge(s.MCPResource(), false)})
	if err != nil || len(cs) != 1 || cs[0].Params["resource_metadata"] != "https://a.example/.well-known/oauth-protected-resource/mcp" ||
		cs[0].Params["scope"] != "stats:read" || cs[0].Params["error"] != "" {
		t.Errorf("401 challenge = %+v, %v", cs, err)
	}
	cs, _ = oauthex.ParseWWWAuthenticate([]string{s.UnauthorizedChallenge(s.APIResource(), true)})
	if cs[0].Params["error"] != "invalid_token" || !strings.HasSuffix(cs[0].Params["resource_metadata"], "/oauth-protected-resource/api/v1") {
		t.Errorf("invalid token challenge = %+v", cs)
	}
	h := s.InsufficientScopeChallenge(s.MCPResource(), []authz.Permission{authz.StatsRead, authz.ConfigWrite, authz.StatsRead})
	cs, err = oauthex.ParseWWWAuthenticate([]string{h})
	if err != nil || cs[0].Scheme != "bearer" || cs[0].Params["error"] != "insufficient_scope" ||
		cs[0].Params["scope"] != "stats:read config:write" || cs[0].Params["resource_metadata"] == "" {
		t.Errorf("403 challenge %q = %+v, %v", h, cs, err)
	}
}

// IAM-5: a consent in an SSO session whose two-step verification came from the org's IdP gives a grant that counts as
// two-step verification there (and only there), like the session.
func TestIDPMFAIn(t *testing.T) {
	sso := authz.Principal{AAL: 2, MFAOrgID: 3}
	if !idpMFAIn(sso, 3) || idpMFAIn(sso, 4) || idpMFAIn(authz.Principal{AAL: 2}, 3) || idpMFAIn(authz.Principal{AAL: 1, MFAOrgID: 3}, 3) {
		t.Error("idpMFAIn")
	}
	if aal, org := grantAAL(iam.User{}, Grant{OrgID: 3, AALFromIdP: idpMFAIn(sso, 3)}); aal != 2 || org != 3 {
		t.Errorf("grant AAL = %d in %d, want 2 in org 3", aal, org)
	}
}
