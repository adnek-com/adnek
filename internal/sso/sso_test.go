package sso

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

// fakeIdP is an OpenID provider on httptest: discovery, JWKS (a generated RSA key), and a token endpoint that
// checks the PKCE verifier and returns an ID token with the claims the test sets.
type fakeIdP struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]string // code → S256 challenge
	claims map[string]any    // extra claims of the next ID token (overrides)
	nonce  string            // nonce of the last authorize request
	signer *rsa.PrivateKey   // nil = key (a different key simulates a forged token)
}

func newFakeIdP(t testing.TB) *fakeIdP {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{key: k, codes: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported": []string{"openid", "email", "profile", "groups"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		challenge, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code")) // single use
		f.mu.Unlock()
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		client, _, ok := r.BasicAuth()
		if !ok {
			client = r.Form.Get("client_id")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": f.idToken(client)})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) idToken(aud string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	c := map[string]any{"iss": f.srv.URL, "sub": "sub-1", "aud": aud, "exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(),
		"nonce": f.nonce, "email": "Ada@Corp.example", "email_verified": true, "name": "Ada", "amr": []string{"pwd", "mfa"},
		"auth_time": now.Unix()}
	for k, v := range f.claims {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	in := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(c)
	sum := sha256.Sum256([]byte(in))
	signer := f.key
	if f.signer != nil {
		signer = f.signer
	}
	sig, _ := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, sum[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// authorize plays the user at the IdP: takes the authorization URL, records nonce and PKCE challenge, and returns
// the callback query.
func (f *fakeIdP) authorize(t *testing.T, authURL string) url.Values {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, f.srv.URL+"/authorize") {
		t.Fatalf("authorization URL %q", authURL)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" ||
		q.Get("redirect_uri") != "https://adnek.example/api/v1/auth/sso/callback" {
		t.Fatalf("authorize query %v", q)
	}
	code := randomString()
	f.mu.Lock()
	f.codes[code], f.nonce = q.Get("code_challenge"), q.Get("nonce")
	f.mu.Unlock()
	return url.Values{"code": {code}, "state": {q.Get("state")}}
}

// memStore is an in-memory Store.
type memStore struct {
	conn       *Connection
	enforced   bool
	domains    map[string]*Domain // verified or not, of org 1
	otherOrg   map[string]uint32  // domains verified by other orgs
	identities map[string]int64
	assertions map[string]time.Time // consumed SAML assertion IDs
	members    map[int64]authz.OrgRole
	elsewhere  map[int64]uint32 // a membership of the user in another org
	owners     int
}

func newMemStore() *memStore {
	return &memStore{domains: map[string]*Domain{}, otherOrg: map[string]uint32{}, identities: map[string]int64{},
		members: map[int64]authz.OrgRole{}, owners: 1, assertions: map[string]time.Time{}}
}

func (m *memStore) SSOConnection(_ context.Context, org uint32) (Connection, error) {
	if m.conn == nil || m.conn.OrgID != org {
		return Connection{}, iam.ErrNotFound
	}
	return *m.conn, nil
}
func (m *memStore) SSOConnectionByID(_ context.Context, id int64) (Connection, error) {
	if m.conn == nil || m.conn.ID != id {
		return Connection{}, iam.ErrNotFound
	}
	return *m.conn, nil
}
func (m *memStore) SaveSSOConnection(_ context.Context, c Connection, enforced bool, _ int64) (Connection, error) {
	c.ID = 1
	m.conn, m.enforced = &c, enforced
	return c, nil
}
func (m *memStore) DeleteSSOConnection(context.Context, uint32) error {
	m.conn, m.enforced = nil, false
	return nil
}
func (m *memStore) SSOEnforced(context.Context, uint32) (bool, error) { return m.enforced, nil }
func (m *memStore) AnySSOEnabled(context.Context) (bool, error) {
	return m.conn != nil && m.conn.Enabled, nil
}
func (m *memStore) VerifiedDomainOrg(_ context.Context, d string) (uint32, error) {
	if o, ok := m.otherOrg[d]; ok {
		return o, nil
	}
	if x, ok := m.domains[d]; ok && x.VerifiedAt != nil {
		return 1, nil
	}
	return 0, iam.ErrNotFound
}
func (m *memStore) OrgDomains(context.Context, uint32) ([]Domain, error) {
	var out []Domain
	for _, d := range m.domains {
		out = append(out, *d)
	}
	return out, nil
}
func (m *memStore) AddOrgDomain(_ context.Context, _ uint32, d, tok string) (Domain, error) {
	if _, ok := m.domains[d]; ok {
		return Domain{}, iam.ErrConflict
	}
	m.domains[d] = &Domain{Domain: d, Token: tok}
	return *m.domains[d], nil
}
func (m *memStore) VerifyOrgDomain(_ context.Context, _ uint32, d string) error {
	now := time.Now()
	m.domains[d].VerifiedAt = &now
	return nil
}
func (m *memStore) DeleteOrgDomain(_ context.Context, _ uint32, d string) error {
	delete(m.domains, d)
	return nil
}
func (m *memStore) IDJAGConnections(_ context.Context, issuer string) ([]Connection, error) {
	if c := m.conn; c != nil && c.Issuer == issuer && c.Type == TypeOIDC && c.Enabled && c.IDJAG {
		return []Connection{*c}, nil
	}
	return nil, nil
}
func (m *memStore) IdentityUser(_ context.Context, conn int64, sub string) (int64, error) {
	if id, ok := m.identities[sub]; ok {
		return id, nil
	}
	return 0, iam.ErrNotFound
}
func (m *memStore) RecordSSOLogin(_ context.Context, w LoginWrite) (authz.OrgRole, bool, error) {
	m.identities[w.Subject] = w.UserID
	_, member := m.members[w.UserID]
	joined := !member && w.JoinRole != ""
	if joined {
		m.members[w.UserID] = w.JoinRole
	} else if w.SetRole != "" && m.members[w.UserID] != authz.RoleOwner {
		m.members[w.UserID] = w.SetRole
	}
	return m.members[w.UserID], joined, nil
}
func (m *memStore) UpdateSAMLMetadata(_ context.Context, _ int64, md string) error {
	now := time.Now()
	m.conn.SAMLMetadata, m.conn.SAMLMetadataAt = md, &now
	return nil
}
func (m *memStore) ConsumeSAMLAssertion(_ context.Context, _ int64, id string, exp time.Time) (bool, error) {
	if _, ok := m.assertions[id]; ok {
		return false, nil
	}
	m.assertions[id] = exp
	return true, nil
}
func (m *memStore) BreakGlassOwners(context.Context, uint32) (int, error) { return m.owners, nil }
func (m *memStore) UserGrants(_ context.Context, uid int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	g := authz.Grants{Orgs: map[uint32]authz.Membership{}}
	if r, ok := m.members[uid]; ok {
		g.Orgs[1] = authz.Membership{Role: r}
	}
	if org, ok := m.elsewhere[uid]; ok {
		g.Orgs[org] = authz.Membership{Role: authz.RoleOwner}
	}
	return g, nil, nil
}

func (m *memStore) Membership(_ context.Context, _ uint32, uid int64) (authz.Membership, error) {
	r, ok := m.members[uid]
	if !ok {
		return authz.Membership{}, iam.ErrNotFound
	}
	return authz.Membership{Role: r}, nil
}

// memUsers is an in-memory Users.
type memUsers struct {
	users    map[int64]iam.User
	sessions map[string]iam.Session
	revoked  []int64
	agents   []iam.AgentChange // what the next watched change suspends or resumes
}

func (u *memUsers) User(_ context.Context, id int64) (iam.User, error) {
	if x, ok := u.users[id]; ok {
		return x, nil
	}
	return iam.User{}, iam.ErrNotFound
}
func (u *memUsers) UserByEmail(_ context.Context, email string) (iam.User, error) {
	for _, x := range u.users {
		if x.Email == strings.ToLower(email) {
			return x, nil
		}
	}
	return iam.User{}, iam.ErrNotFound
}
func (u *memUsers) CreateUser(_ context.Context, in iam.NewUser) (iam.User, error) {
	x := iam.User{ID: int64(len(u.users) + 1), Email: in.Email, Name: in.Name, Status: "active"}
	if in.Verified {
		now := time.Now()
		x.EmailVerifiedAt = &now
	}
	u.users[x.ID] = x
	return x, nil
}
func (u *memUsers) StartSSOSession(_ context.Context, uid, conn int64, aal uint8, at time.Time, mfa string, _ iam.Client) (iam.NewSession, error) {
	s := iam.Session{ID: int64(len(u.sessions) + 1), UserID: uid, AuthMethod: "sso", AAL: aal, AuthTime: at, SSOConnectionID: conn, IDPMFA: mfa,
		ExpiresAt: time.Now().Add(time.Hour)}
	c := randomString()
	u.sessions[c] = s
	return iam.NewSession{Cookie: c, Session: s}, nil
}
func (u *memUsers) AuthenticateSession(_ context.Context, c string) (authz.Principal, iam.Session, error) {
	s, ok := u.sessions[c]
	if !ok {
		return authz.Principal{}, s, iam.ErrUnauthenticated
	}
	return authz.Principal{Kind: authz.KindUser, UserID: s.UserID, Cred: authz.Credential{Type: authz.CredSession, ID: s.ID},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleOwner}}}, AuthTime: time.Now()}, s, nil
}
func (u *memUsers) Logout(_ context.Context, id int64) error {
	u.revoked = append(u.revoked, id)
	return nil
}

func (u *memUsers) WatchAgents(context.Context, int64) (iam.AgentChanges, error) {
	return func(context.Context) ([]iam.AgentChange, error) { return u.agents, nil }, nil
}

type harness struct {
	idp    *fakeIdP
	store  *memStore
	users  *memUsers
	svc    *Service
	events []audit.Event
}

func newHarness(t testing.TB) *harness {
	t.Helper()
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sealer, _ := iam.NewSealer(key)
	h := &harness{idp: newFakeIdP(t), store: newMemStore(), users: &memUsers{users: map[int64]iam.User{}, sessions: map[string]iam.Session{}}}
	var err error
	h.svc, err = New(h.store, h.users, Config{BaseURL: "https://adnek.example/", Sealer: sealer, HTTP: http.DefaultClient, AllowHTTP: true,
		Audit: func(_ context.Context, e audit.Event) { h.events = append(h.events, e) },
		LookupTXT: func(_ context.Context, name string) ([]string, error) {
			if name == "_adnek-challenge.corp.example" {
				return []string{"adnek-verification=" + h.store.domains["corp.example"].Token}, nil
			}
			return nil, errors.New("no such host")
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := h.svc.AddDomain(ctx, 1, "Corp.Example"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyDomain(ctx, 1, "corp.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Save(ctx, 1, 1, Input{Issuer: h.idp.srv.URL, ClientID: "adnek", ClientSecret: "s3cret", JITEnabled: true,
		DefaultRole: authz.RoleViewer, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	return h
}

// get runs a handler; cookies are sent as given and the response returned.
func (h *harness) get(path string, cookies ...*http.Cookie) *http.Response {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	h.svc.Mount(mux)
	mux.ServeHTTP(w, r)
	return w.Result()
}

func cookie(res *http.Response, name string) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == name && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

// login runs start → IdP → callback and returns the callback response.
func (h *harness) login(t *testing.T, start string, tamper func(url.Values)) *http.Response {
	t.Helper()
	res := h.get(start)
	st := cookie(res, stateCookie)
	if res.StatusCode != http.StatusFound || st == nil {
		t.Fatalf("start = %d %v", res.StatusCode, res.Header)
	}
	q := h.idp.authorize(t, res.Header.Get("Location"))
	if tamper != nil {
		tamper(q)
	}
	return h.get(CallbackPath+"?"+q.Encode(), st)
}

func TestSSOLoginJIT(t *testing.T) {
	h := newHarness(t)
	res := h.login(t, StartPath+"?email=ada@corp.example&return_to=/sites/1", nil)
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusFound || loc != "/sites/1" {
		t.Fatalf("callback = %d %q", res.StatusCode, loc)
	}
	sc := cookie(res, sessionCookie)
	if sc == nil || !sc.Secure || !sc.HttpOnly {
		t.Fatalf("session cookie %+v", sc)
	}
	s := h.users.sessions[sc.Value]
	if s.AuthMethod != "sso" || s.SSOConnectionID != 1 || s.AAL != 2 {
		t.Errorf("session %+v (amr mfa → AAL 2)", s)
	}
	if u := h.users.users[s.UserID]; u.Email != "ada@corp.example" {
		t.Errorf("JIT user %+v", u)
	}
	if h.store.members[s.UserID] != authz.RoleViewer {
		t.Errorf("JIT role %q", h.store.members[s.UserID])
	}
	actions := map[string]bool{}
	for _, e := range h.events {
		actions[e.Action] = true
	}
	if !actions["sso.login"] || !actions["member.joined"] || !actions["user.created"] {
		t.Errorf("audit %v", actions)
	}

	// A second sign-in reuses the linked identity and replaces the browser's session.
	res2 := h.get(StartPath+"?reauth=1&return_to=/x", sc)
	authURL, _ := url.Parse(res2.Header.Get("Location"))
	if authURL.Query().Get("prompt") != "login" || authURL.Query().Get("max_age") != "0" {
		t.Errorf("reauth must force a fresh IdP sign-in: %v", authURL.Query())
	}
	q := h.idp.authorize(t, res2.Header.Get("Location"))
	res3 := h.get(CallbackPath+"?"+q.Encode(), cookie(res2, stateCookie), sc)
	if res3.Header.Get("Location") != "/x" || len(h.users.revoked) != 1 || len(h.users.users) != 1 {
		t.Errorf("re-SSO = %q, revoked %v, users %d", res3.Header.Get("Location"), h.users.revoked, len(h.users.users))
	}
}

func TestSSOLoginFailures(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, tc := range map[string]struct {
		claims map[string]any
		forge  bool
		tamper func(url.Values)
		want   string
	}{
		"state mismatch":       {tamper: func(q url.Values) { q.Set("state", "x") }, want: "state"},
		"code replay or wrong": {tamper: func(q url.Values) { q.Set("code", "nope") }, want: "token"},
		"idp error":            {tamper: func(q url.Values) { q.Del("code"); q.Set("error", "access_denied") }, want: "idp"},
		"email unverified":     {claims: map[string]any{"email_verified": false}, want: "email_unverified"},
		"entra xms_edov":       {claims: map[string]any{"email_verified": nil, "xms_edov": true}, want: ""},
		"wrong audience":       {claims: map[string]any{"aud": "someone-else"}, want: "token"},
		"expired":              {claims: map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}, want: "token"},
		"wrong issuer":         {claims: map[string]any{"iss": "https://evil.example"}, want: "token"},
		"nonce mismatch":       {claims: map[string]any{"nonce": "other"}, want: "token"},
		"forged signature":     {forge: true, want: "token"},
		"unverified domain":    {claims: map[string]any{"email": "eve@elsewhere.example"}, want: "domain"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.idp.claims = tc.claims
			if tc.forge {
				h.idp.signer = other
			}
			res := h.login(t, StartPath+"?email=ada@corp.example", tc.tamper)
			loc := res.Header.Get("Location")
			if tc.want == "" {
				if loc != "/" || cookie(res, sessionCookie) == nil {
					t.Fatalf("callback = %q, want a session", loc)
				}
				return
			}
			if loc != "/login?sso_error="+tc.want || cookie(res, sessionCookie) != nil {
				t.Fatalf("callback = %q, want sso_error=%s and no session", loc, tc.want)
			}
			if tc.want == "state" { // no connection known yet: nothing to attribute the failure to
				return
			}
			last := h.events[len(h.events)-1]
			if last.Action != "sso.login" || last.Outcome != audit.Failure || last.OrgID != 1 {
				t.Errorf("audit %+v", last)
			}
		})
	}
}

func TestSSORoleMappingAndJITOff(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	in := Input{Issuer: h.idp.srv.URL, ClientID: "adnek", JITEnabled: true, DefaultRole: authz.RoleViewer, Enabled: true,
		RoleMapping: []RoleMap{{Group: "analysts", Role: authz.RoleAnalyst}, {Group: "admins", Role: authz.RoleAdmin}}}
	if _, err := h.svc.Save(ctx, 1, 1, in); err != nil {
		t.Fatal(err)
	}
	h.idp.claims = map[string]any{"groups": []string{"analysts", "admins", "other"}}
	res := h.login(t, StartPath+"?email=ada@corp.example", nil)
	uid := h.users.sessions[cookie(res, sessionCookie).Value].UserID
	if h.store.members[uid] != authz.RoleAdmin {
		t.Fatalf("mapped role %q, want the highest (admin)", h.store.members[uid])
	}
	// Agents the member supervised and no longer covers are suspended: audited per agent, in the agent's org.
	h.users.agents = []iam.AgentChange{{OrgID: 1, Agent: iam.ServiceAccount{ID: 7, SupervisorUserID: uid}, Suspended: true}}
	h.idp.claims = map[string]any{"groups": "analysts"} // a single string works too; the role follows the IdP
	h.login(t, StartPath+"?email=ada@corp.example", nil)
	if h.store.members[uid] != authz.RoleAnalyst {
		t.Errorf("role after group change %q", h.store.members[uid])
	}
	if i := slices.IndexFunc(h.events, func(e audit.Event) bool { return e.Action == "service_account.suspended" }); i < 0 ||
		h.events[i].TargetID != "7" || h.events[i].OrgID != 1 || h.events[i].Details["reason"] != "member_role_changed" {
		t.Errorf("agent suspension audit = %+v", h.events)
	}
	h.users.agents = nil
	h.store.members[uid] = authz.RoleOwner // owners are never changed by mappings
	h.login(t, StartPath+"?email=ada@corp.example", nil)
	if h.store.members[uid] != authz.RoleOwner {
		t.Errorf("owner changed to %q", h.store.members[uid])
	}

	in.JITEnabled = false
	if _, err := h.svc.Save(ctx, 1, 1, in); err != nil {
		t.Fatal(err)
	}
	h.idp.claims = map[string]any{"sub": "sub-2", "email": "bob@corp.example"}
	if loc := h.login(t, StartPath+"?email=bob@corp.example", nil).Header.Get("Location"); loc != "/login?sso_error=no_account" {
		t.Errorf("JIT off, unknown user = %q", loc)
	}
}

func TestSSOStartDiscovery(t *testing.T) {
	h := newHarness(t)
	for _, email := range []string{"x@unknown.example", "not-an-email", ""} {
		res := h.get(StartPath + "?email=" + url.QueryEscape(email))
		if res.Header.Get("Location") != "/login?sso_error=unavailable" || cookie(res, stateCookie) != nil {
			t.Errorf("%q: %q", email, res.Header.Get("Location"))
		}
	}
	// Open redirects are dropped.
	res := h.login(t, StartPath+"?email=ada@corp.example&return_to=//evil.example", nil)
	if loc := res.Header.Get("Location"); loc != "/" {
		t.Errorf("return_to //evil = %q", loc)
	}
	// Test mode: owners only; nothing is provisioned.
	if res := h.get(StartPath + "?test=1&org=1"); res.StatusCode != http.StatusNotFound {
		t.Errorf("test without session = %d", res.StatusCode)
	}
	sc := &http.Cookie{Name: sessionCookie, Value: "owner"}
	h.users.sessions["owner"] = iam.Session{ID: 99, UserID: 1}
	before := len(h.store.identities)
	res = h.get(StartPath+"?test=1&org=1", sc)
	q := h.idp.authorize(t, res.Header.Get("Location"))
	h.idp.claims = map[string]any{"sub": "sub-test", "email": "tester@corp.example"}
	res = h.get(CallbackPath+"?"+q.Encode(), cookie(res, stateCookie), sc)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/settings/sso?") || !strings.Contains(loc, "sso_test=ok") ||
		cookie(res, sessionCookie) != nil || len(h.store.identities) != before {
		t.Errorf("test sign-in = %q", loc)
	}
}

func TestSSOSaveValidation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	base := Input{Issuer: h.idp.srv.URL, ClientID: "adnek", DefaultRole: authz.RoleViewer, Enabled: true}
	for name, mut := range map[string]func(*Input){
		"owner mapping":     func(in *Input) { in.RoleMapping = []RoleMap{{Group: "x", Role: authz.RoleOwner}} },
		"owner default":     func(in *Input) { in.DefaultRole = authz.RoleOwner },
		"issuer with query": func(in *Input) { in.Issuer = "https://idp.example/?x=1" },
		"bad domain":        func(in *Input) { in.AllowedDomains = []string{"not a domain"} },
		"required, off":     func(in *Input) { in.Required, in.Enabled = true, false },
	} {
		in := base
		mut(&in)
		if _, err := h.svc.Save(ctx, 1, 1, in); !errors.Is(err, iam.ErrInvalidInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	h.store.owners = 0
	in := base
	in.Required = true
	if _, err := h.svc.Save(ctx, 1, 1, in); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Errorf("required without a break-glass owner: %v", err)
	}
	h.store.owners = 1
	if s, err := h.svc.Save(ctx, 1, 1, in); err != nil || !s.Required {
		t.Fatalf("required: %v %+v", err, s)
	}
	if err := h.svc.DeleteDomain(ctx, 1, "corp.example"); !errors.Is(err, iam.ErrInvalidInput) {
		t.Errorf("removing the last verified domain while required: %v", err)
	}
	// A domain another org verified cannot be claimed; a missing TXT record is a clear 422.
	h.store.otherOrg["taken.example"] = 2
	if _, err := h.svc.AddDomain(ctx, 1, "taken.example"); !errors.Is(err, iam.ErrConflict) {
		t.Errorf("taken domain: %v", err)
	}
	if _, err := h.svc.AddDomain(ctx, 1, "new.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyDomain(ctx, 1, "new.example"); err == nil || !strings.Contains(err.Error(), "_adnek-challenge.new.example") {
		t.Errorf("verify without record: %v", err)
	}
	r, err := h.svc.Test(ctx, h.idp.srv.URL)
	if err != nil || !r.OK || r.Keys != 1 || !r.GroupsScope {
		t.Errorf("test = %+v %v", r, err)
	}
	if r, _ := h.svc.Test(ctx, h.idp.srv.URL+"/wrong"); r.OK || r.Error == "" {
		t.Errorf("test of a wrong issuer = %+v", r)
	}
}
