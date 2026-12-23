//go:build integration

package oauth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"golang.org/x/oauth2"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/oauth"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

const password = "correct horse battery staple"

type recorder struct {
	mu      sync.Mutex
	actions []string
	events  []audit.Event
}

func (r *recorder) Write(_ context.Context, e audit.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions = append(r.actions, e.Action)
	r.events = append(r.events, e)
}

// last returns the latest event of action (zero if none).
func (r *recorder) last(action string) audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].Action == action {
			return r.events[i]
		}
	}
	return audit.Event{}
}

func (r *recorder) has(a string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.actions, a)
}

// env is an adnek instance with the authorization server and a protected /mcp on an httptest server, a CIMD
// document host (TLS) and a logged-in analyst.
type env struct {
	ctx    context.Context
	db     *postgres.DB
	srv    *oauth.Server
	base   string
	cimd   string // client_id URL of the test client metadata document
	cookie string // session of the analyst
	user   iam.User
	org    uint32
	site   uint32
	audit  *recorder
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := authz.System(t.Context()) // seeding and checks act as the operator (every org, row-level security)
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	svc, err := iam.New(db, iam.Config{SecretKey: bytes.Repeat([]byte{1}, 32), RPID: "adnek.test", RPOrigins: []string{"https://adnek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	o, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	st, err := db.CreateSite(ctx, o.ID, "Shop", "shop.example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateUser(ctx, iam.NewUser{Email: "ana@example.com", Password: password, Verified: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.AddMember(ctx, authz.Principal{Kind: authz.KindSystem}, o.ID, u.ID, authz.Membership{Role: authz.RoleAnalyst}); err != nil {
		t.Fatal(err)
	}
	res, err := svc.LoginPassword(ctx, u.Email, password, iam.Client{IP: netip.MustParseAddr("203.0.113.9")}, "")
	if err != nil || res.Session == nil {
		t.Fatalf("login = %+v, %v", res, err)
	}
	e := &env{ctx: ctx, db: db, cookie: res.Session.Cookie, user: u, org: o.ID, site: st.ID, audit: &recorder{}}

	// Client metadata document host.
	docs := http.NewServeMux()
	cimdTS := httptest.NewTLSServer(docs)
	t.Cleanup(cimdTS.Close)
	e.cimd = cimdTS.URL + "/client.json"
	docs.HandleFunc("GET /client.json", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Test Agent","redirect_uris":["http://127.0.0.1/callback"],
			"grant_types":["authorization_code","refresh_token"],"token_endpoint_auth_method":"none"}`, e.cimd)
	})

	ts := httptest.NewUnstartedServer(nil)
	e.base = "http://" + ts.Listener.Addr().String()
	e.srv, err = oauth.New(oauth.Config{BaseURL: e.base, DCR: true}, oauth.Deps{
		Store: db, Audit: e.audit, CIMDClient: cimdTS.Client(),
		Session: func(r *http.Request) (authz.Principal, error) {
			c, err := r.Cookie("s")
			if err != nil {
				return authz.Principal{}, err
			}
			p, _, err := svc.AuthenticateSession(r.Context(), c.Value)
			return p, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	e.srv.Mount(mux)
	mux.HandleFunc("/mcp", e.protected)
	ts.Config.Handler = mux
	ts.Start()
	t.Cleanup(ts.Close)
	return e
}

// protected stands in for the auth middleware in front of /mcp: bearer → VerifyToken, 401 with resource_metadata,
// and a 403 insufficient_scope challenge for the permission named in ?need= (hierarchy via authz.Decide).
func (e *env) protected(w http.ResponseWriter, r *http.Request) {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	p, err := e.srv.VerifyToken(r.Context(), tok, e.srv.MCPResource())
	if err != nil {
		w.Header().Set("WWW-Authenticate", e.srv.UnauthorizedChallenge(e.srv.MCPResource(), tok != ""))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	need := authz.Permission(r.URL.Query().Get("need"))
	if need == "" {
		need = authz.StatsRead
	}
	d := authz.Decide(p, need, authz.Site(e.org, e.site, true))
	if d.Outcome == authz.InsufficientScope {
		w.Header().Set("WWW-Authenticate", e.srv.InsufficientScopeChallenge(e.srv.MCPResource(), d.Scopes))
		w.WriteHeader(http.StatusForbidden)
		return
	}
	fmt.Fprintf(w, "user=%d scopes=%v outcome=%d", p.UserID, p.Cred.Scopes, d.Outcome)
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// authorizeQuery builds an authorization request for clientID with a fixed verifier.
func authorizeQuery(clientID, redirect string, extra url.Values) (url.Values, string) {
	verifier := oauth2.GenerateVerifier()
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {"st"},
		"code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)}, "code_challenge_method": {"S256"}}
	for k, v := range extra {
		q[k] = v
	}
	return q, verifier
}

func (e *env) authorize(t *testing.T, q url.Values) *http.Response {
	t.Helper()
	resp, err := noRedirect.Get(e.base + "/oauth/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (e *env) do(t *testing.T, method, path, body string, cookie bool, hdr ...string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequestWithContext(e.ctx, method, e.base+path, strings.NewReader(body))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	if cookie {
		req.AddCookie(&http.Cookie{Name: "s", Value: e.cookie})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp, m
}

// decide posts the consent decision and returns the parsed redirect_to.
func (e *env) decide(t *testing.T, q url.Values, d oauth.Decision) url.Values {
	t.Helper()
	d.Request = q.Encode()
	b, _ := json.Marshal(d)
	resp, m := e.do(t, http.MethodPost, "/oauth/authorize/decision", string(b), true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decision = %d %v", resp.StatusCode, m)
	}
	u, err := url.Parse(m["redirect_to"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func (e *env) approve(t *testing.T, q url.Values, scopes ...authz.Permission) string {
	t.Helper()
	if scopes == nil {
		scopes = []authz.Permission{authz.StatsRead}
	}
	r := e.decide(t, q, oauth.Decision{Approve: true, OrgID: e.org, Scopes: scopes})
	if r.Get("code") == "" || r.Get("iss") != e.base || r.Get("state") != "st" {
		t.Fatalf("approve redirect = %v", r)
	}
	return r.Get("code")
}

func (e *env) token(t *testing.T, form url.Values) (int, map[string]any) {
	t.Helper()
	resp, err := http.PostForm(e.base+"/oauth/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

func (e *env) exchange(t *testing.T, clientID, code, verifier, redirect string, extra url.Values) (int, map[string]any) {
	t.Helper()
	f := url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirect}}
	for k, v := range extra {
		f[k] = v
	}
	return e.token(t, f)
}

// mcp calls the protected endpoint with tok.
func (e *env) mcp(t *testing.T, tok, need string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(e.ctx, http.MethodPost, e.base+"/mcp?need="+need, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func (e *env) register(t *testing.T, meta string) (int, map[string]any) {
	t.Helper()
	resp, m := e.do(t, http.MethodPost, "/oauth/register", meta, false)
	return resp.StatusCode, m
}

// TestConformance is the §12.4 "MCP auth conformance" list against a real database.
func TestConformance(t *testing.T) {
	e := setup(t)
	const loopback = "http://127.0.0.1/callback"

	// DCR client used by several cases (native: loopback redirect allowed).
	status, reg := e.register(t, `{"client_name":"CLI","redirect_uris":["http://127.0.0.1:1234/callback"],"application_type":"native"}`)
	if status != http.StatusCreated || reg["token_endpoint_auth_method"] != "none" {
		t.Fatalf("register = %d %v", status, reg)
	}
	dcr := reg["client_id"].(string)

	t.Run("unauthenticated 401 carries resource_metadata and scope", func(t *testing.T) {
		resp, err := http.Post(e.base+"/mcp", "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		cs, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
		if resp.StatusCode != http.StatusUnauthorized || len(cs) != 1 || cs[0].Params["resource_metadata"] != e.base+"/.well-known/oauth-protected-resource/mcp" ||
			cs[0].Params["scope"] != "stats:read" {
			t.Errorf("401 = %d %+v", resp.StatusCode, cs)
		}
	})

	t.Run("DCR rejects custom schemes and loopback for web clients", func(t *testing.T) {
		for _, meta := range []string{
			`{"redirect_uris":["myapp://callback"]}`,
			`{"redirect_uris":["http://app.example/cb"]}`,
			`{"redirect_uris":["http://127.0.0.1/cb"],"application_type":"web"}`,
			`{"redirect_uris":[]}`,
		} {
			if status, m := e.register(t, meta); status != 400 || m["error"] != "invalid_redirect_uri" {
				t.Errorf("%s = %d %v", meta, status, m)
			}
		}
		if status, m := e.register(t, `{"redirect_uris":["https://app.example/cb"],"grant_types":["client_credentials"]}`); status != 400 {
			t.Errorf("client_credentials = %d %v", status, m)
		}
	})

	t.Run("unknown client and wrong redirect_uri show a local error page, never redirect", func(t *testing.T) {
		for name, q := range map[string]url.Values{
			"unknown client":         first(authorizeQuery("dcr_nope", loopback, nil)),
			"wrong redirect":         first(authorizeQuery(dcr, "http://127.0.0.1:1234/evil", nil)),
			"https instead":          first(authorizeQuery(dcr, "https://attacker.example/callback", nil)),
			"cimd mismatch redirect": first(authorizeQuery(e.cimd, "https://attacker.example/cb", nil)),
		} {
			resp := e.authorize(t, q)
			if resp.StatusCode != http.StatusBadRequest || resp.Header.Get("Location") != "" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
				t.Errorf("%s = %d Location=%q", name, resp.StatusCode, resp.Header.Get("Location"))
			}
		}
	})

	t.Run("redirected errors carry state and iss", func(t *testing.T) {
		plain, _ := authorizeQuery(dcr, loopback, url.Values{"code_challenge_method": {"plain"}, "code_challenge": {strings.Repeat("a", 43)}})
		target, _ := authorizeQuery(e.cimd, loopback, url.Values{"resource": {"https://elsewhere.example/mcp"}})
		scope, _ := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"members:manage"}})
		for name, c := range map[string]struct {
			q    url.Values
			want string
		}{"PKCE plain": {plain, "invalid_request"}, "resource mismatch": {target, "invalid_target"}, "IAM scope": {scope, "invalid_scope"}} {
			resp := e.authorize(t, c.q)
			loc, _ := url.Parse(resp.Header.Get("Location"))
			if resp.StatusCode != http.StatusFound || loc.Query().Get("error") != c.want || loc.Query().Get("iss") != e.base || loc.Query().Get("state") != "st" {
				t.Errorf("%s = %d %s", name, resp.StatusCode, loc)
			}
		}
		q, _ := authorizeQuery(e.cimd, loopback, nil)
		r := e.decide(t, q, oauth.Decision{Approve: false})
		if r.Get("error") != "access_denied" || r.Get("iss") != e.base || r.Get("state") != "st" || r.Get("code") != "" {
			t.Errorf("deny redirect = %v", r)
		}
		if !e.audit.has("oauth.consent_denied") {
			t.Error("deny not audited")
		}
	})

	t.Run("loopback redirect with a different port is accepted", func(t *testing.T) {
		q, _ := authorizeQuery(dcr, "http://127.0.0.1:55555/callback", nil)
		resp := e.authorize(t, q)
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/oauth/consent?") {
			t.Errorf("authorize = %d %s", resp.StatusCode, resp.Header.Get("Location"))
		}
	})

	t.Run("consent is session only and CSRF-protected", func(t *testing.T) {
		q, _ := authorizeQuery(e.cimd, loopback, nil)
		if resp, m := e.do(t, http.MethodGet, "/oauth/authorize/details?"+q.Encode(), "", false); resp.StatusCode != http.StatusUnauthorized || m["error"] != "login_required" {
			t.Errorf("details without session = %d %v", resp.StatusCode, m)
		}
		b, _ := json.Marshal(oauth.Decision{Request: q.Encode(), Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead}})
		if resp, _ := e.do(t, http.MethodPost, "/oauth/authorize/decision", string(b), true, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != http.StatusForbidden {
			t.Errorf("cross-site decision = %d", resp.StatusCode)
		}
	})

	t.Run("consent details", func(t *testing.T) {
		q, _ := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"stats:read sites:read config:write"}})
		resp, m := e.do(t, http.MethodGet, "/oauth/authorize/details?"+q.Encode(), "", true)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("details = %d %v", resp.StatusCode, m)
		}
		b, _ := json.Marshal(m)
		var d oauth.ConsentDetails
		_ = json.Unmarshal(b, &d)
		if d.Client.Name != "Test Agent" || d.Client.VerifiedHost != "127.0.0.1" || !d.Client.LoopbackOnly || d.Resource != e.base+"/mcp" ||
			len(d.Orgs) != 1 || !d.Orgs[0].Available || !slices.Equal(d.Orgs[0].Scopes, []authz.Permission{authz.StatsRead, authz.SitesRead}) ||
			d.Scopes[2].Default || d.DefaultDuration != 30 {
			t.Errorf("details = %s", b)
		}
		// config:write is not grantable while the org's MCP scope ceiling lacks it: the decision refuses it.
		b, _ = json.Marshal(oauth.Decision{Request: q.Encode(), Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.ConfigWrite}})
		if resp, m := e.do(t, http.MethodPost, "/oauth/authorize/decision", string(b), true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("config:write decision = %d %v", resp.StatusCode, m)
		}
		// With config:write in the ceiling it is offered.
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_scope_ceiling = '{stats:read,config:write}' WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
		_, m = e.do(t, http.MethodGet, "/oauth/authorize/details?"+q.Encode(), "", true)
		b, _ = json.Marshal(m)
		d = oauth.ConsentDetails{}
		_ = json.Unmarshal(b, &d)
		if len(d.Orgs) != 1 || !slices.Contains(d.Orgs[0].Scopes, authz.ConfigWrite) {
			t.Errorf("details with config:write in the ceiling = %s", b)
		}
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_scope_ceiling = '{stats:read}' WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("consent toolsets narrow the grant", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"stats:read"}})
		bad, _ := json.Marshal(oauth.Decision{Request: q.Encode(), Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead},
			Toolsets: []string{"admin"}})
		if resp, m := e.do(t, http.MethodPost, "/oauth/authorize/decision", string(bad), true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("unknown toolset = %d %v", resp.StatusCode, m)
		}
		r := e.decide(t, q, oauth.Decision{Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead},
			Toolsets: []string{"reporting", "insights"}})
		status, tok := e.exchange(t, e.cimd, r.Get("code"), verifier, loopback, nil)
		if status != 200 {
			t.Fatalf("token = %d %v", status, tok)
		}
		p, err := e.srv.VerifyToken(e.ctx, tok["access_token"].(string), e.srv.MCPResource())
		if err != nil || !slices.Equal(p.Cred.Restrictions.Toolsets, []string{"insights", "reporting"}) || p.Cred.Restrictions.Mode() != authz.WriteDirect {
			t.Errorf("restrictions = %+v, %v (people act directly)", p.Cred.Restrictions, err)
		}
	})

	t.Run("consent for /mcp/readonly is read-only and lasts at most 30 days", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"stats:read"}, "resource": {e.srv.MCPReadOnlyResource()}})
		long, _ := json.Marshal(oauth.Decision{Request: q.Encode(), Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead},
			DurationDays: 90})
		if resp, m := e.do(t, http.MethodPost, "/oauth/authorize/decision", string(long), true); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("90 days = %d %v", resp.StatusCode, m)
		}
		r := e.decide(t, q, oauth.Decision{Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead},
			Toolsets: []string{"reporting"}})
		status, tok := e.exchange(t, e.cimd, r.Get("code"), verifier, loopback, nil)
		if status != 200 {
			t.Fatalf("token = %d %v", status, tok)
		}
		// The same audience as /mcp, but the grant itself is read-only: on /mcp too.
		p, err := e.srv.VerifyToken(e.ctx, tok["access_token"].(string), e.srv.MCPResource())
		if err != nil || p.Cred.Restrictions.Mode() != authz.WriteRead || !slices.Equal(p.Cred.Restrictions.Toolsets, []string{"reporting"}) {
			t.Errorf("restrictions = %+v, %v (want read, the consent's toolsets)", p.Cred.Restrictions, err)
		}
		var end time.Time
		if err := e.db.Pool.QueryRow(e.ctx, `SELECT expires_at FROM oauth_grants ORDER BY id DESC LIMIT 1`).Scan(&end); err != nil ||
			time.Until(end) > 30*24*time.Hour {
			t.Errorf("grant ends %v (%v), want within 30 days", end, err)
		}
	})

	t.Run("CIMD client without resource gets an /mcp token with the granted subset", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"stats:read sites:read"}})
		code := e.approve(t, q, authz.StatsRead) // sites:read unticked
		status, tok := e.exchange(t, e.cimd, code, verifier, loopback, nil)
		if status != 200 || tok["scope"] != "stats:read" || tok["token_type"] != "Bearer" || tok["expires_in"] != 3600.0 ||
			!strings.HasPrefix(tok["access_token"].(string), "adko_") || !strings.HasPrefix(tok["refresh_token"].(string), "adkr_") {
			t.Fatalf("token = %d %v", status, tok)
		}
		at := tok["access_token"].(string)
		p, err := e.srv.VerifyToken(e.ctx, at, e.srv.MCPResource())
		if err != nil || p.Cred.Type != authz.CredOAuth || p.Cred.ClientID != e.cimd || p.OrgID != e.org || p.UserID != e.user.ID ||
			p.Cred.Resource != e.base+"/mcp" || !slices.Equal(p.Cred.Scopes, []authz.Permission{authz.StatsRead}) {
			t.Errorf("principal = %+v, %v", p, err)
		}
		if _, err := e.srv.VerifyToken(e.ctx, at, e.srv.APIResource()); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("audience mismatch: err = %v", err)
		}
		if resp := e.mcp(t, at, "stats:read"); resp.StatusCode != http.StatusOK {
			t.Errorf("mcp = %d", resp.StatusCode)
		}
		// A write outside the org's MCP scope ceiling ([stats:read]) is a policy denial, never a step-up.
		if resp := e.mcp(t, at, "goals:write"); resp.StatusCode != http.StatusOK || resp.Header.Get("WWW-Authenticate") != "" {
			t.Errorf("goals:write outside the ceiling = %d %v", resp.StatusCode, resp.Header)
		}
		// Scope challenge: stats:read token on a write permission the user holds and the ceiling allows → 403 with the
		// scope to add.
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_scope_ceiling = '{stats:read,config:write}' WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
		resp := e.mcp(t, at, "goals:write")
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_scope_ceiling = '{stats:read}' WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
		cs, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
		if resp.StatusCode != http.StatusForbidden || len(cs) != 1 || cs[0].Params["error"] != "insufficient_scope" || cs[0].Params["scope"] != "goals:write" ||
			cs[0].Params["resource_metadata"] != e.base+"/.well-known/oauth-protected-resource/mcp" {
			t.Errorf("insufficient_scope = %d %+v", resp.StatusCode, cs)
		}
	})

	t.Run("resource mismatch at the token endpoint is invalid_target", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, url.Values{"resource": {e.base + "/mcp"}})
		code := e.approve(t, q)
		if status, m := e.exchange(t, e.cimd, code, verifier, loopback, url.Values{"resource": {e.base + "/api/v1"}}); status != 400 || m["error"] != "invalid_target" {
			t.Errorf("exchange = %d %v", status, m)
		}
		// An /api/v1 grant is rejected at /mcp (audience binding).
		q, verifier = authorizeQuery(e.cimd, loopback, url.Values{"resource": {strings.ToUpper(e.base[:4]) + e.base[4:] + "/api/v1"}})
		code = e.approve(t, q)
		status, tok := e.exchange(t, e.cimd, code, verifier, loopback, url.Values{"resource": {e.base + "/api/v1"}})
		if status != 200 {
			t.Fatalf("api exchange = %d %v", status, tok)
		}
		if resp := e.mcp(t, tok["access_token"].(string), ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("/api/v1 token at /mcp = %d", resp.StatusCode)
		}
		status, m := e.token(t, url.Values{"grant_type": {"refresh_token"}, "client_id": {e.cimd},
			"refresh_token": {tok["refresh_token"].(string)}, "resource": {e.base + "/mcp"}})
		if status != 400 || m["error"] != "invalid_target" {
			t.Errorf("refresh with other resource = %d %v", status, m)
		}
	})

	t.Run("PKCE and client binding at the token endpoint", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, nil)
		code := e.approve(t, q)
		if status, m := e.exchange(t, e.cimd, code, oauth2.GenerateVerifier(), loopback, nil); status != 400 || m["error"] != "invalid_grant" {
			t.Errorf("wrong verifier = %d %v", status, m)
		}
		if status, m := e.exchange(t, dcr, code, verifier, loopback, nil); status != 400 || m["error"] != "invalid_grant" {
			t.Errorf("other client = %d %v", status, m)
		}
		if status, m := e.exchange(t, "dcr_unknown", code, verifier, loopback, nil); status != 401 || m["error"] != "invalid_client" {
			t.Errorf("unknown client = %d %v", status, m)
		}
	})

	t.Run("code replay revokes the grant", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, nil)
		code := e.approve(t, q)
		status, tok := e.exchange(t, e.cimd, code, verifier, loopback, nil)
		if status != 200 {
			t.Fatalf("exchange = %d %v", status, tok)
		}
		// GAP-2: another client holding the used code gets invalid_grant and cannot revoke the grant.
		if status, m := e.exchange(t, dcr, code, verifier, loopback, nil); status != 400 || m["error"] != "invalid_grant" {
			t.Errorf("foreign replay = %d %v", status, m)
		}
		if _, err := e.srv.VerifyToken(e.ctx, tok["access_token"].(string), e.srv.MCPResource()); err != nil {
			t.Errorf("a foreign client's replay revoked the grant: %v", err)
		}
		if status, m := e.exchange(t, e.cimd, code, verifier, loopback, nil); status != 400 || m["error"] != "invalid_grant" {
			t.Errorf("replay = %d %v", status, m)
		}
		if _, err := e.srv.VerifyToken(e.ctx, tok["access_token"].(string), e.srv.MCPResource()); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Errorf("token after replay: %v", err)
		}
		if !e.audit.has("oauth.code_reuse") {
			t.Error("code reuse not audited")
		}
	})

	t.Run("refresh rotation and reuse detection", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, url.Values{"scope": {"stats:read sites:read"}})
		code := e.approve(t, q, authz.StatsRead, authz.SitesRead)
		_, tok := e.exchange(t, e.cimd, code, verifier, loopback, nil)
		refresh := func(rt string, extra ...string) (int, map[string]any) {
			f := url.Values{"grant_type": {"refresh_token"}, "client_id": {e.cimd}, "refresh_token": {rt}}
			for i := 0; i+1 < len(extra); i += 2 {
				f.Set(extra[i], extra[i+1])
			}
			return e.token(t, f)
		}
		if status, m := refresh(tok["refresh_token"].(string), "scope", "stats:read visits:read"); status != 400 || m["error"] != "invalid_scope" {
			t.Errorf("widening refresh = %d %v", status, m)
		}
		status, tok2 := refresh(tok["refresh_token"].(string), "resource", e.base+"/mcp", "scope", "stats:read")
		if status != 200 || tok2["refresh_token"] == tok["refresh_token"] || tok2["scope"] != "stats:read" {
			t.Fatalf("rotation = %d %v", status, tok2)
		}
		// IAM-6: the narrowed scope applies to the new access token.
		if p, err := e.srv.VerifyToken(e.ctx, tok2["access_token"].(string), e.srv.MCPResource()); err != nil || !slices.Equal(p.Cred.Scopes, []authz.Permission{authz.StatsRead}) {
			t.Errorf("narrowed token scopes = %v, %v", p.Cred.Scopes, err)
		}
		if resp := e.mcp(t, tok2["access_token"].(string), ""); resp.StatusCode != http.StatusOK {
			t.Errorf("rotated token = %d", resp.StatusCode)
		}
		if status, m := refresh(tok["refresh_token"].(string)); status != 400 || m["error"] != "invalid_grant" {
			t.Errorf("reuse = %d %v", status, m)
		}
		if resp := e.mcp(t, tok2["access_token"].(string), ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("token after reuse = %d (grant must be revoked)", resp.StatusCode)
		}
		if status, _ := refresh(tok2["refresh_token"].(string)); status != 400 {
			t.Errorf("refresh of a revoked grant = %d", status)
		}
		if !e.audit.has("oauth.refresh_reuse") {
			t.Error("refresh reuse not audited")
		}
	})

	t.Run("revocation", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, nil)
		_, tok := e.exchange(t, e.cimd, e.approve(t, q), verifier, loopback, nil)
		revoke := func(client, token string) int {
			resp, err := http.PostForm(e.base+"/oauth/revoke", url.Values{"client_id": {client}, "token": {token}})
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			return resp.StatusCode
		}
		if revoke(dcr, tok["refresh_token"].(string)) != 200 || e.mcp(t, tok["access_token"].(string), "").StatusCode != http.StatusOK {
			t.Error("another client revoked the grant")
		}
		if revoke(e.cimd, tok["refresh_token"].(string)) != 200 || e.mcp(t, tok["access_token"].(string), "").StatusCode != http.StatusUnauthorized {
			t.Error("revocation not effective on the next request")
		}
		if revoke(e.cimd, "adko_garbage") != 200 {
			t.Error("unknown token must get 200")
		}
	})

	t.Run("MCP switch disables grants and consent", func(t *testing.T) {
		q, verifier := authorizeQuery(e.cimd, loopback, nil)
		_, tok := e.exchange(t, e.cimd, e.approve(t, q), verifier, loopback, nil)
		at := tok["access_token"].(string)
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_enabled = false WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
		if e.mcp(t, at, "").StatusCode != http.StatusUnauthorized {
			t.Error("token works with MCP disabled")
		}
		q2, _ := authorizeQuery(e.cimd, loopback, nil)
		_, m := e.do(t, http.MethodGet, "/oauth/authorize/details?"+q2.Encode(), "", true)
		if orgs := m["orgs"].([]any); orgs[0].(map[string]any)["reason"] != "mcp_disabled" {
			t.Errorf("org with MCP off = %v", orgs)
		}
		if _, err := e.db.Pool.Exec(e.ctx, `UPDATE org_policies SET mcp_enabled = true WHERE org_id = $1`, e.org); err != nil {
			t.Fatal(err)
		}
		if e.mcp(t, at, "").StatusCode != http.StatusOK {
			t.Error("token dead after MCP re-enabled")
		}
	})

	t.Run("go-sdk client: DCR flow", func(t *testing.T) { e.sdkFlow(t, false) })
	t.Run("go-sdk client: CIMD flow", func(t *testing.T) { e.sdkFlow(t, true) })

	// Last: both limits are per client address and every request here comes from 127.0.0.1.
	t.Run("per-IP limits on metadata document fetches and registration", func(t *testing.T) {
		limited := false
		for i := range 25 { // uncached ids (the document's client_id does not match, so nothing is cached)
			q, _ := authorizeQuery(e.cimd+"?n="+fmt.Sprint(i), loopback, nil)
			resp := e.authorize(t, q)
			if resp.StatusCode == http.StatusTooManyRequests {
				limited = resp.Header.Get("Retry-After") != "" && i >= 15 // a few fetches happened in earlier subtests
				break
			}
		}
		if !limited {
			t.Error("uncached metadata fetches beyond 20 per 10 min were not answered 429 with Retry-After")
		}
		q, _ := authorizeQuery(e.cimd, loopback, nil) // cached documents are still served
		if resp := e.authorize(t, q); resp.StatusCode != http.StatusFound {
			t.Errorf("cached client while limited = %d", resp.StatusCode)
		}
		for range 10 {
			resp, m := e.do(t, http.MethodPost, "/oauth/register", `{"redirect_uris":["https://app.example/cb"]}`, false)
			if resp.StatusCode == http.StatusTooManyRequests {
				if resp.Header.Get("Retry-After") == "" || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
					t.Errorf("register 429 headers = %v", resp.Header)
				}
				return
			}
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("register = %d %v", resp.StatusCode, m)
			}
		}
		t.Error("registration was never rate limited (10/h per IP)")
	})

	t.Run("cleanup", func(t *testing.T) {
		if err := e.srv.Cleanup(e.ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func first(q url.Values, _ string) url.Values { return q }

// sdkFlow runs the go-sdk's AuthorizationCodeHandler against the server: 401 → PRM → AS metadata →
// registration (DCR or CIMD) → browser (authorize + consent decision) → iss check → token exchange.
func (e *env) sdkFlow(t *testing.T, cimd bool) {
	resp, err := http.Post(e.base+"/mcp", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL: "http://127.0.0.1/callback",
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			r, err := noRedirect.Get(args.URL)
			if err != nil {
				return nil, err
			}
			r.Body.Close()
			loc, err := url.Parse(r.Header.Get("Location"))
			if err != nil || r.StatusCode != http.StatusFound || loc.Path != "/oauth/consent" {
				return nil, fmt.Errorf("authorize = %d %s", r.StatusCode, loc)
			}
			cb := e.decide(t, loc.Query(), oauth.Decision{Approve: true, OrgID: e.org, Scopes: []authz.Permission{authz.StatsRead}})
			return &auth.AuthorizationResult{Code: cb.Get("code"), State: cb.Get("state"), Iss: cb.Get("iss")}, nil
		},
	}
	if cimd {
		cfg.ClientIDMetadataDocumentConfig = &auth.ClientIDMetadataDocumentConfig{URL: e.cimd}
	} else {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName: "SDK", RedirectURIs: []string{"http://127.0.0.1/callback"}, GrantTypes: []string{"authorization_code", "refresh_token"},
		}}
	}
	h, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(e.ctx, http.MethodPost, e.base+"/mcp", nil)
	if err := h.Authorize(e.ctx, req, resp); err != nil {
		t.Fatal(err)
	}
	ts, err := h.TokenSource(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := ts.Token()
	if err != nil {
		t.Fatal(err)
	}
	if tok.Extra("scope") != "stats:read" || tok.RefreshToken == "" {
		t.Errorf("sdk token scope = %v, refresh %t", tok.Extra("scope"), tok.RefreshToken != "")
	}
	if r := e.mcp(t, tok.AccessToken, ""); r.StatusCode != http.StatusOK {
		t.Errorf("mcp with sdk token = %d", r.StatusCode)
	}
	// The SDK refreshes through the rotation path.
	tok.Expiry = tok.Expiry.Add(-2 * oauth.AccessTTL)
	conf := &oauth2.Config{ClientID: clientIDOf(t, e, tok), Endpoint: oauth2.Endpoint{TokenURL: e.base + "/oauth/token", AuthStyle: oauth2.AuthStyleInParams}}
	nt, err := conf.TokenSource(e.ctx, tok).Token()
	if err != nil || nt.AccessToken == tok.AccessToken || nt.RefreshToken == tok.RefreshToken {
		t.Errorf("oauth2 refresh = %v, %v", nt, err)
	}
}

// clientIDOf finds the client of a token through its grant (the SDK does not expose the registered id).
func clientIDOf(t *testing.T, e *env, tok *oauth2.Token) string {
	t.Helper()
	p, err := e.srv.VerifyToken(e.ctx, tok.AccessToken, e.srv.MCPResource())
	if err != nil {
		t.Fatal(err)
	}
	return p.Cred.ClientID
}
