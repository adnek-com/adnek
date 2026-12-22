//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// stack is a running server (all roles) on real Postgres and ClickHouse.
type stack struct {
	t    *testing.T
	ctx  context.Context
	base string
	db   *postgres.DB
	svc  *iam.Service
}

func startStack(t *testing.T) *stack {
	t.Helper()
	ctx := t.Context()
	pgc, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, pgc)
	if err != nil {
		t.Fatal(err)
	}
	pgURL, err := pgc.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	// Analytics reads go through the read user of deploy/compose and its row policies, which must be in place.
	chc, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"),
		testcontainers.WithEnv(map[string]string{"ADNEK_READER_PASSWORD": "reader"}),
		testcontainers.WithFiles(testcontainers.ContainerFile{HostFilePath: "../../deploy/compose/clickhouse-reader.xml",
			ContainerFilePath: "/etc/clickhouse-server/users.d/adnek-reader.xml", FileMode: 0o644}))
	testcontainers.CleanupContainer(t, chc)
	if err != nil {
		t.Fatal(err)
	}
	chURL, err := chc.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	readURL := strings.Replace(chURL, "//adnek:adnek@", "//adnek_reader:reader@", 1)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	for k, v := range map[string]string{
		"ADNEK_ROLES": "all", "ADNEK_HTTP_ADDR": addr, "ADNEK_METRICS_ADDR": "127.0.0.1:0", "ADNEK_BASE_URL": "http://" + addr,
		"ADNEK_POSTGRES_URL": pgURL, "ADNEK_CLICKHOUSE_URL": chURL, "ADNEK_CLICKHOUSE_READ_URL": readURL,
		"ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES": "true", "ADNEK_NATS_URL": "", "ADNEK_NATS_DATA_DIR": t.TempDir(),
		"ADNEK_VALKEY_URL": "", "ADNEK_MIGRATE_ON_START": "true", "ADNEK_LOG_LEVEL": "error",
		"ADNEK_SECRET_KEY": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=",
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, cfg, "test") }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("Run returned %v after shutdown", err)
		}
	})
	s := &stack{t: t, ctx: authz.System(ctx), base: "http://" + addr} // seeding and checks act as the operator (every org)
	eventually(t, 60*time.Second, func() error {
		res, err := http.Get(s.base + "/readyz")
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("readyz %d", res.StatusCode)
		}
		return nil
	})
	if s.db, err = postgres.Open(ctx, pgURL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.db.Close)
	key, _ := cfg.Key()
	if s.svc, err = iam.New(s.db, iam.Config{SecretKey: key}); err != nil {
		t.Fatal(err)
	}
	return s
}

// cred is how a request authenticates: a session cookie value or a bearer token.
type cred struct{ cookie, bearer string }

type resp struct {
	code   int
	header http.Header
	body   map[string]any
	raw    string
}

func (r resp) str(k string) string { s, _ := r.body[k].(string); return s }
func (r resp) num(k string) int64  { f, _ := r.body[k].(float64); return int64(f) }

var cookieRE = regexp.MustCompile(`__Host-adnek_session=([^;]*)`)

// session returns the new session cookie set by r ("" if none).
func (r resp) session() string {
	if m := cookieRE.FindStringSubmatch(r.header.Get("Set-Cookie")); m != nil {
		return m[1]
	}
	return ""
}

func (s *stack) do(c cred, method, path string, body any, headers ...string) resp {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(s.ctx, method, s.base+path, rd)
	req.Header.Set("Content-Type", "application/json")
	if c.cookie != "" {
		req.Header.Set("Cookie", "__Host-adnek_session="+c.cookie)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for _, h := range headers {
		k, v, _ := strings.Cut(h, ": ")
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := resp{code: res.StatusCode, header: res.Header, raw: string(b)}
	_ = json.Unmarshal(b, &out.body)
	return out
}

// must fails unless the response has status want.
func (s *stack) must(want int, r resp) resp {
	s.t.Helper()
	if r.code != want {
		s.t.Fatalf("status = %d, want %d: %s", r.code, want, r.raw)
	}
	return r
}

const pw = "correct horse battery staple"

// code returns the current TOTP code of the admin after forgetting the last used step (replay protection would
// otherwise make the test wait 30 s per use).
func (s *stack) code(secret string) string {
	s.t.Helper()
	s.exec(`UPDATE users SET totp_last_step = NULL WHERE totp_secret_enc IS NOT NULL`)
	return totp(s.t, secret, 0)
}

func totp(t *testing.T, secret string, offset int64) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return iam.TOTPCode(key, time.Now().Unix()/30+offset)
}

// login signs in with the password (users without a second factor) and returns the session cookie.
func (s *stack) login(email string) string {
	s.t.Helper()
	r := s.must(http.StatusOK, s.do(cred{}, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": email, "password": pw}))
	if r.session() == "" {
		s.t.Fatalf("no session for %s: %s", email, r.raw)
	}
	return r.session()
}

// member creates a user with a password and adds them to org with role.
func (s *stack) member(email string, org uint32, role authz.OrgRole) iam.User {
	s.t.Helper()
	u, err := s.svc.CreateUser(s.ctx, iam.NewUser{Email: email, Password: pw, Verified: true})
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.svc.AddMember(s.ctx, authz.Principal{Kind: authz.KindSystem}, org, u.ID, authz.Membership{Role: role}); err != nil {
		s.t.Fatal(err)
	}
	return u
}

func (s *stack) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Pool.Exec(s.ctx, sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

// TestIAMEndToEnd covers the IAM flows against the running server: first-admin setup, password + TOTP login,
// PAT -> query, step-up, per-org idle timeout, CSRF, session-only, credential intersection, account recovery,
// tenant isolation over every generated OpenAPI operation, audit.
func TestIAMEndToEnd(t *testing.T) {
	s := startStack(t)
	anon := cred{}

	// --- Setup: first admin (§5.9).
	if r := s.must(http.StatusOK, s.do(anon, http.MethodGet, "/api/v1/auth/setup", nil)); r.body["setup_required"] != true || r.body["totp"] != true {
		t.Fatalf("setup status = %s", r.raw)
	}
	setupTok, err := s.svc.SetupToken(s.ctx) // the server printed one to its log; any unused one works
	if err != nil || setupTok == "" {
		t.Fatalf("setup token: %q %v", setupTok, err)
	}
	// SUP-6: a new setup link replaces the open ones of earlier starts (only the latest logged URLs work).
	s.exec(`UPDATE auth_links SET created_at = now() - interval '1 hour' WHERE purpose = 'setup'`)
	if setupTok, err = s.svc.SetupToken(s.ctx); err != nil {
		t.Fatal(err)
	}
	var open int
	if err := s.db.Pool.QueryRow(s.ctx, `SELECT count(*) FROM auth_links WHERE purpose = 'setup'`).Scan(&open); err != nil || open != 1 {
		t.Errorf("open setup links = %d, %v; want 1", open, err)
	}
	setup := map[string]any{"token": setupTok, "email": "Admin@A.example", "password": pw, "name": "Ada",
		"org_name": "Org A", "site_name": "Site A", "domain": "a.example", "timezone": "Europe/Berlin"}
	s.must(http.StatusNotFound, s.do(anon, http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": "nope", "email": "x@a.example", "password": pw}))
	r := s.must(http.StatusCreated, s.do(anon, http.MethodPost, "/api/v1/auth/setup", setup))
	orgA, siteA := uint32(r.body["org_ids"].([]any)[0].(float64)), uint32(r.num("site_id"))
	adminID := r.num("user_id")
	if r := s.do(anon, http.MethodPost, "/api/v1/auth/setup", setup); r.code != http.StatusBadRequest && r.code != http.StatusNotFound {
		t.Errorf("setup token reuse = %d", r.code)
	}

	// --- Password login (no second factor yet) -> session.
	s.must(http.StatusUnauthorized, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": "wrong password here!!"}))
	s.must(http.StatusUnauthorized, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "nobody@a.example", "password": pw}))
	a := cred{cookie: s.login("admin@a.example")}
	if c := s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": pw}).header.Get("Set-Cookie"); !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "Secure") || !strings.Contains(c, "SameSite=Lax") {
		t.Errorf("cookie flags: %s", c)
	}
	me := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/me", nil))
	if u := me.body["user"].(map[string]any); u["email"] != "admin@a.example" || u["instance_admin"] != true || u["email_verified"] != true {
		t.Errorf("me = %s", me.raw)
	}

	// --- Enrol TOTP: begin, confirm (session rotates to AAL 2, recovery codes shown once).
	secret := s.must(http.StatusOK, s.do(a, http.MethodPost, "/api/v1/me/totp", nil)).str("secret")
	s.must(http.StatusUnauthorized, s.do(a, http.MethodPost, "/api/v1/me/totp/confirm", map[string]any{"secret": secret, "code": "000000"}))
	r = s.must(http.StatusOK, s.do(a, http.MethodPost, "/api/v1/me/totp/confirm", map[string]any{"secret": secret, "code": totp(t, secret, 0)}))
	recovery := r.body["recovery_codes"].([]any)
	if len(recovery) != 10 || r.session() == "" {
		t.Fatalf("confirm totp: %s", r.raw)
	}
	s.must(http.StatusUnauthorized, s.do(a, http.MethodGet, "/api/v1/me", nil)) // rotated: the old cookie is revoked
	a = cred{cookie: r.session()}

	// --- Logout, then password + TOTP. No session before the second factor.
	s.must(http.StatusNoContent, s.do(a, http.MethodPost, "/api/v1/auth/logout", nil))
	s.must(http.StatusUnauthorized, s.do(a, http.MethodGet, "/api/v1/me", nil))
	r = s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": pw}))
	if r.str("status") != "second_factor_required" || r.session() != "" || r.str("attempt_token") == "" {
		t.Fatalf("login with totp = %s (cookie %q)", r.raw, r.session())
	}
	attempt := r.str("attempt_token")
	s.must(http.StatusUnauthorized, s.do(anon, http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": attempt, "code": "123456"}))
	r = s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": attempt, "code": s.code(secret)}))
	a = cred{cookie: r.session()}
	if s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/me", nil)).body["user"].(map[string]any)["aal"] != 2.0 {
		t.Error("TOTP login is not AAL 2")
	}

	// --- PAT -> /api/v1/query.
	r = s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "cli", "scopes": []string{"stats:read"}}))
	pat := cred{bearer: r.str("token")}
	if !strings.HasPrefix(pat.bearer, "adkp_") || r.body["expires_at"] == nil {
		t.Fatalf("pat = %s", r.raw)
	}
	today := time.Now().UTC().Format(time.DateOnly)
	q := map[string]any{"site_ids": []uint32{siteA}, "from": today, "to": today, "metrics": []string{"visitors"}}
	s.must(http.StatusOK, s.do(pat, http.MethodPost, "/api/v1/query", q))
	s.must(http.StatusForbidden, s.do(pat, http.MethodPost, "/api/v1/sites/"+fmt.Sprint(siteA)+"/goals", map[string]any{"name": "g", "match_type": "event_name", "match_value": "x"}))

	// --- CSRF: cookie-authenticated cross-site writes are rejected; same-origin ones pass.
	for _, h := range []string{"Sec-Fetch-Site: cross-site", "Origin: http://evil.example"} {
		if r := s.do(a, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "x", "scopes": []string{"stats:read"}}, h); r.code != http.StatusForbidden || r.str("type") != "csrf" {
			t.Errorf("CSRF with %s = %d %s", h, r.code, r.raw)
		}
	}

	// --- Step-up: an old sign-in needs /auth/reauth (password + code) for sensitive operations.
	s.exec(`UPDATE sessions SET auth_time = now() - interval '11 minutes' WHERE revoked_at IS NULL AND user_id = $1`, adminID)
	r = s.do(a, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "late", "scopes": []string{"stats:read"}})
	if r.code != http.StatusUnauthorized || r.str("type") != "reauth_required" || r.str("method") != "any" {
		t.Fatalf("stale session = %d %s", r.code, r.raw)
	}
	s.must(http.StatusUnauthorized, s.do(a, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw})) // TOTP user: code needed
	r = s.must(http.StatusOK, s.do(a, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw, "code": s.code(secret)}))
	a = cred{cookie: r.session()}

	// --- Org B with its own owner; objects in org A to aim at.
	orgBRow, err := s.db.CreateOrg(s.ctx, "Org B")
	if err != nil {
		t.Fatal(err)
	}
	orgB := orgBRow.ID
	siteBRow, err := s.db.CreateSite(s.ctx, orgB, "Site B", "b.example", "UTC", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	s.member("owner@b.example", orgB, authz.RoleOwner)
	b := cred{cookie: s.login("owner@b.example")}
	bPAT := cred{bearer: s.must(http.StatusCreated, s.do(b, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgB, "name": "b",
		"scopes": []string{"stats:read", "config:write", "members:manage", "service_accounts:manage", "security:manage"}})).str("token")}

	sa := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/service-accounts", orgA), map[string]any{"name": "ci", "role": "analyst"})).num("id")
	saTok := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/service-accounts/%d/tokens", orgA, sa),
		map[string]any{"name": "deploy", "scopes": []string{"stats:read"}})).num("id")
	inv := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/invitations", orgA), map[string]any{"email": "new@a.example", "role": "viewer"}))
	invID := int64(inv.body["invitation"].(map[string]any)["id"].(float64))
	inviteURL, _ := inv.body["invite_url"].(string)
	if !strings.Contains(inviteURL, "/invite?token=") {
		t.Fatalf("no-SMTP invitation must return the link: %s", inv.raw)
	}
	goal := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", siteA), map[string]any{"name": "Signup", "match_type": "event_name", "match_value": "signup"})).num("id")
	calcBody := map[string]any{"name": "Pages per visitor", "op": "ratio", "metric_a": "pageviews", "metric_b": "visitors", "format": "number"}
	calcA := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/calculated-metrics", orgA), calcBody)).num("id")
	segment := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/segments", map[string]any{"site_id": siteA, "name": "DE", "filter": "country==DE", "visibility": "org"})).num("id")
	kpiWidget := map[string]any{"id": "k", "type": "kpi", "x": 0, "y": 0, "w": 12, "h": 2, "metrics": []string{"visitors"}}
	dashboard := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/dashboards", map[string]any{"site_id": siteA, "name": "Board", "visibility": "org", "widgets": []any{kpiWidget}})).num("id")
	shareRes := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/dashboards/%d/shares", dashboard), map[string]any{}))
	dashShare := int64(shareRes.body["share"].(map[string]any)["id"].(float64))
	// Org A objects addressed by their own id (SEC-05: a session of org B must reach none of them).
	funnelA := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/funnels", siteA), map[string]any{"name": "Checkout",
		"steps": []map[string]any{{"type": "path_equals", "value": "/"}, {"type": "path_equals", "value": "/buy"}}})).num("id")
	annotationA := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/annotations", map[string]any{"site_id": siteA, "day": "2026-01-01", "note": "Deploy A"})).num("id")
	reportA := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/custom-reports", map[string]any{"site_id": siteA, "name": "Report A",
		"definition": map[string]any{"metrics": []string{"visitors"}}, "visibility": "org"})).num("id")
	// The public link works without a credential; org B cannot revoke it (isolation below).
	if r := s.must(http.StatusOK, s.do(anon, http.MethodGet, "/api/v1/public/dashboards/"+shareRes.str("token"), nil)); r.str("name") != "Board" {
		t.Errorf("public dashboard = %s", r.raw)
	}
	// Notifications: a webhook channel, an alert and a weekly report of org A.
	alertBody := map[string]any{"name": "Low", "metric": "visits", "filter": "", "period": "day", "condition": "below", "threshold": 10,
		"channels": map[string]any{"member_ids": []int64{adminID}, "channel_ids": []int64{}}}
	reportBody := map[string]any{"name": "Weekly", "site_ids": []uint32{siteA}, "period": "weekly", "send_hour": 8, "timezone": "UTC",
		"csv": false, "member_ids": []int64{adminID}, "enabled": true, "sections": []map[string]any{{"kind": "kpis", "metrics": []string{"visits"}}}}
	channelBody := map[string]any{"name": "#ops", "kind": "webhook", "url": "https://hooks.example/adnek"}
	chRes := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/notification-channels", orgA), channelBody))
	channelID := int64(chRes.body["channel"].(map[string]any)["id"].(float64))
	if secret, _ := chRes.body["secret"].(string); !strings.HasPrefix(secret, "whsec_") {
		t.Fatalf("webhook secret not returned once: %s", chRes.raw)
	}
	alertID := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/alerts", siteA), alertBody)).num("id")
	reportID := s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/reports", orgA), reportBody)).num("id")
	// The SSRF guard refuses a channel test to a non-public host (hooks.example does not resolve publicly).
	if r := s.must(http.StatusOK, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/notification-channels/%d/test", orgA, channelID), nil)); r.str("status") != "failed" {
		t.Errorf("channel test = %s", r.raw)
	}
	sessions := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/me/sessions", nil)).body["sessions"].([]any)
	aSession := int64(sessions[0].(map[string]any)["id"].(float64))
	aTokens := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/me/tokens", nil)).body["tokens"].([]any)
	aPAT := int64(aTokens[0].(map[string]any)["id"].(float64))
	siteA2 := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites", map[string]any{"name": "Site A2", "domain": "a2.example", "timezone": "UTC", "currency": "EUR"})).num("id")
	groupA := s.must(http.StatusCreated, s.do(a, http.MethodPost, "/api/v1/sites", map[string]any{"kind": "group", "name": "Group A",
		"site_ids": []int64{int64(siteA), siteA2}})).num("id")

	// --- Tenant isolation (§12.4): every operation with ids, called by org B's owner on org A's ids -> 404.
	ids := map[string]string{
		"org_id": fmt.Sprint(orgA), "user_id": fmt.Sprint(adminID), "site_id": fmt.Sprint(siteA), "goalId": fmt.Sprint(goal),
		"token_id": fmt.Sprint(saTok), "share_id": fmt.Sprint(dashShare),
		"alertId": fmt.Sprint(alertID), "reportId": fmt.Sprint(reportID), "channelId": fmt.Sprint(channelID),
		"domain":   "a.example", // SSO domains (internal/api/sso.go)
		"funnelId": fmt.Sprint(funnelA), "metricId": fmt.Sprint(calcA),
		"visit_id": "x", "visitor_id": "x", "recording_id": "x", "webhookId": "1", "dimensionId": "1", "fingerprint": "x", "key_id": "1", "store": "apple", // opaque keys; the site check answers first
	}
	idFor := func(path string) string { // {id} means a different object per path
		switch {
		case strings.HasPrefix(path, "/api/v1/sites/"):
			return fmt.Sprint(siteA)
		case strings.Contains(path, "/invitations/"):
			return fmt.Sprint(invID)
		case strings.Contains(path, "/service-accounts/"):
			return fmt.Sprint(sa)
		case strings.Contains(path, "/sessions/"):
			return fmt.Sprint(aSession)
		case strings.Contains(path, "/tokens/"):
			return fmt.Sprint(aPAT)
		case strings.HasPrefix(path, "/api/v1/segments/"):
			return fmt.Sprint(segment)
		case strings.HasPrefix(path, "/api/v1/dashboards/"):
			return fmt.Sprint(dashboard)
		case strings.HasPrefix(path, "/api/v1/annotations/"):
			return fmt.Sprint(annotationA)
		case strings.HasPrefix(path, "/api/v1/custom-reports/"):
			return fmt.Sprint(reportA)
		}
		return "1" // passkeys: admin A's first passkey id would be 1
	}
	bodies := map[string]any{
		"createGoal":                map[string]any{"name": "x", "match_type": "event_name", "match_value": "x"},
		"setMemberSiteGrant":        map[string]any{"role": "viewer"},
		"createInvitation":          map[string]any{"email": "x@b.example", "role": "viewer"},
		"createServiceAccount":      map[string]any{"name": "x", "role": "viewer"},
		"createServiceAccountToken": map[string]any{"name": "x", "scopes": []string{"stats:read"}},
		"updatePolicies":            map[string]any{"mfa_required": true, "session_idle_minutes": 60, "session_max_hours": 24, "token_max_days": 30, "allow_non_expiring_tokens": false, "mcp_enabled": true, "mcp_scope_ceiling": []string{"stats:read"}},
		"addPasskey":                map[string]any{"state": "x", "credential": map[string]any{}, "name": "x"},
		"deleteSite":                map[string]any{"confirm_name": "Site A"},
		"trashSite":                 map[string]any{"confirm_name": "Site A"},
		"updateSegment":             map[string]any{"name": "x"},
		"getTransitions":            map[string]any{"page": "/", "from": "2026-01-01", "to": "2026-01-01"},
		"getHeatmap":                map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"updateOrg":                 map[string]any{"name": "x"},
		"deleteOrg":                 map[string]any{"confirm_name": "Org A"},
		"renamePasskey":             map[string]any{"name": "x"},
		"runWidget":                 map[string]any{"from": "2026-01-01", "to": "2026-01-01", "widget": kpiWidget},
		"createAlert":               alertBody,
		"previewAlert":              map[string]any{"metric": "visits", "filter": "", "period": "day", "condition": "below", "threshold": 10},
		"updateAlert":               map[string]any{"enabled": false},
		"createReport":              reportBody,
		"previewReport":             reportBody,
		"updateReport":              map[string]any{"enabled": false},
		"createNotificationChannel": channelBody,
		"updateNotificationChannel": map[string]any{"name": "x"},
		"createFunnel":              map[string]any{"name": "x", "steps": []map[string]any{{"type": "path_equals", "value": "/"}, {"type": "path_equals", "value": "/a"}}},
		"previewFunnel":             map[string]any{"from": "2026-01-01", "to": "2026-01-01", "steps": []map[string]any{{"type": "path_equals", "value": "/"}, {"type": "path_equals", "value": "/a"}}},
		"runFunnel":                 map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"runFunnels":                map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"getInsights":               map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"runRetention":              map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"runExperiments":            map[string]any{"from": "2026-01-01", "to": "2026-01-01", "goal_id": 1},
		"getPaths":                  map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"findDataSubject":           map[string]any{"by": "visitor_id", "value": "0123456789abcdef"},
		"exportDataSubject":         map[string]any{"by": "visitor_id", "value": "0123456789abcdef"},
		"deleteDataSubject":         map[string]any{"by": "visitor_id", "value": "0123456789abcdef", "expected_visits": 1},
		"createEventWebhook":        map[string]any{"channel_id": channelID, "events": []string{"goal"}},
		"exportSitePDF":             map[string]any{"title": "x", "from": "2026-01-01", "to": "2026-01-01", "blocks": []map[string]any{{"kind": "kpis", "metrics": []string{"visits"}}}},
		"updateSiteSearch":          map[string]any{"params": []string{"q"}},
		"createCustomDimension":     map[string]any{"name": "x", "key": "x", "scope": "visit"},
		"createCalculatedMetric":    calcBody,
		"getAttribution":            map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"updateChannelRules":        map[string]any{"rules": []map[string]any{{"name": "x", "conditions": []map[string]string{{"field": "utm_medium", "op": "eq", "value": "x"}}}}},

		"updateSSO":                   map[string]any{"issuer": "https://idp.example", "client_id": "x", "client_secret": "x", "jit_enabled": true, "default_role": "viewer", "enabled": false, "required": false},
		"testSSO":                     map[string]any{"issuer": "https://idp.example"},
		"updateDataExport":            map[string]any{"enabled": true, "endpoint": "https://s3.example.com", "bucket": "bkt", "access_key_id": "x", "secret_access_key": "x"},
		"addOrgDomain":                map[string]any{"domain": "b.example"},
		"createSiteKey":               map[string]any{"name": "x"},
		"setErrorGroupState":          map[string]any{"state": "ignored"},
		"runSiteGroupFunnel":          map[string]any{"from": "2026-01-01", "to": "2026-01-01", "steps": []map[string]any{{"site_id": siteA}, {"site_id": siteA2}}},
		"createGroupFunnel":           map[string]any{"name": "x", "steps": []map[string]any{{"site_id": siteA}, {"site_id": siteA2}}},
		"runGroupFunnel":              map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"runGroupFunnels":             map[string]any{"from": "2026-01-01", "to": "2026-01-01"},
		"updateMyToken":               map[string]any{"restrictions": map[string]any{}},
		"updateServiceAccountToken":   map[string]any{"restrictions": map[string]any{}},
		"updateMyOAuthGrant":          map[string]any{"restrictions": map[string]any{}},
		"setWriteWithoutConfirmation": map[string]any{"enabled": false},
	}
	var spec struct {
		Paths map[string]map[string]struct {
			OperationID string `json:"operationId"`
			RequestBody any    `json:"requestBody"`
		} `json:"paths"`
	}
	specRes, err := http.Get(s.base + "/api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(specRes.Body).Decode(&spec)
	specRes.Body.Close()
	param := regexp.MustCompile(`\{([^}]+)\}`)
	checked, seen := 0, map[string]bool{}
	for path, ops := range spec.Paths {
		if !strings.HasPrefix(path, "/api/v1/") || !strings.Contains(path, "{") || strings.Contains(path, "{token}") {
			continue
		}
		url := param.ReplaceAllStringFunc(path, func(p string) string {
			name := strings.Trim(p, "{}")
			if name == "id" {
				return idFor(path)
			}
			if v, ok := ids[name]; ok {
				return v
			}
			t.Fatalf("%s: no id for %s", path, name)
			return ""
		})
		for method, o := range ops {
			var body any
			if o.RequestBody != nil {
				body = map[string]any{}
				if b, ok := bodies[o.OperationID]; ok {
					body = b
				}
			}
			if strings.HasSuffix(path, "/live") {
				continue // a 404 is a plain response here too, but a 200 would stream; covered by getRealtime
			}
			r := s.do(b, strings.ToUpper(method), url, body)
			if r.code != http.StatusNotFound {
				t.Errorf("isolation: %s %s (%s) as org B = %d %s, want 404", strings.ToUpper(method), url, o.OperationID, r.code, r.raw)
			}
			checked++
			seen[o.OperationID] = true
		}
	}
	if checked < 30 {
		t.Errorf("isolation checked only %d operations", checked)
	}
	for _, id := range []string{"listAuditEvents", "exportAuditEvents", "resendInvitation", "listOrgTokens", "revokeOrgToken", "updateSegment", "deleteSegment",
		"updateAlert", "deleteAlert", "testAlert", "updateReport", "testReport", "testNotificationChannel", "listDeliveries",
		"listVisits", "getVisit", "getVisitorProfile", "getUserProfile", "runRetention",
		"listRawEvents", "getDataExport", "updateDataExport", "deleteDataExport", "trashSite", "listTrashedSites", "restoreSite",
		"getDashboard", "updateDashboard", "deleteDashboard", "duplicateDashboard", "createDashboardShare", "revokeDashboardShare", "runWidget",
		"createCalculatedMetric", "updateCalculatedMetric", "deleteCalculatedMetric", "listEventProps",
		"getAttribution", "getChannelRules", "updateChannelRules"} {
		if !seen[id] {
			t.Errorf("isolation did not cover %s", id)
		}
	}
	// The audit log shows org A's IAM events to its admin, and none of org B's.
	// Page through: the isolation walk above writes more than one page of authz.denied entries.
	actions := map[string]bool{}
	for cursor, page := "", 0; page < 50; page++ {
		res := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/orgs/%d/audit-events?limit=100&cursor=%s", orgA, strings.ReplaceAll(cursor, "+", "%2B")), nil)).body
		for _, e := range res["events"].([]any) {
			actions[e.(map[string]any)["action"].(string)] = true
		}
		next, _ := res["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if !actions["service_account.created"] || !actions["invitation.created"] || !actions["token.created"] {
		t.Errorf("org A audit log = %v", actions)
	}
	evsB := s.must(http.StatusOK, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/orgs/%d/audit-events?limit=100", orgB), nil)).body["events"].([]any)
	for _, e := range evsB {
		if strings.Contains(fmt.Sprint(e), "a.example") {
			t.Errorf("org B audit log shows org A: %v", e)
		}
	}
	// Instance-wide log (§11.1): the instance admin's session only; org owners, PATs and anonymous callers get 404.
	for _, path := range []string{"/api/v1/instance/audit-events", "/api/v1/instance/audit-events/export", "/api/v1/instance/orgs"} {
		for name, c := range map[string]cred{"org B owner": b, "org B PAT": bPAT, "instance admin PAT": pat} {
			if r := s.do(c, http.MethodGet, path, nil); r.code != http.StatusNotFound {
				t.Errorf("%s as %s = %d %s, want 404", path, name, r.code, r.raw)
			}
		}
		if r := s.do(anon, http.MethodGet, path, nil); r.code != http.StatusUnauthorized {
			t.Errorf("%s anonymous = %d", path, r.code)
		}
	}
	inst := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/instance/audit-events?limit=100", nil)).body["events"].([]any)
	instOrgs := map[float64]bool{}
	for _, e := range inst {
		id, _ := e.(map[string]any)["org_id"].(float64)
		instOrgs[id] = true
	}
	// Org B's entries may be older than the last 100 (the isolation sweep audits many denials in org A): filtered below.
	if !instOrgs[float64(orgA)] || !instOrgs[0] {
		t.Errorf("instance log orgs = %v, want A and instance-level", instOrgs)
	}
	instB := s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/instance/audit-events?org_id=%d", orgB), nil)).body["events"].([]any)
	if len(instB) == 0 {
		t.Error("instance log has no entries of org B")
	}
	for _, e := range instB {
		if m := e.(map[string]any); m["org_id"] != float64(orgB) || m["org_name"] != "Org B" {
			t.Errorf("instance log filtered to org B shows %v", m)
		}
	}
	if csv := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/instance/audit-events/export", nil)).raw; !strings.HasPrefix(csv, "occurred_at,org_id,org_name,") {
		t.Errorf("instance export header = %.80s", csv)
	}
	if orgs := s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/instance/orgs", nil)).body["orgs"].([]any); len(orgs) != 2 {
		t.Errorf("instance orgs = %v", orgs)
	}
	// Access to the instance log is itself audited, a filtered view also in that org's log; probes are denials.
	for _, q := range []string{
		`SELECT count(*) FROM audit_events WHERE action = 'instance.audit_viewed' AND org_id IS NULL`,
		fmt.Sprintf(`SELECT count(*) FROM audit_events WHERE action = 'instance.audit_viewed' AND org_id = %d`, orgB),
		`SELECT count(*) FROM audit_events WHERE action = 'instance.audit_exported'`,
		`SELECT count(*) FROM audit_events WHERE action = 'authz.denied' AND org_id IS NULL AND details->>'permission' = 'instance:admin'`,
	} {
		var n int
		if err := s.db.Pool.QueryRow(s.ctx, q).Scan(&n); err != nil || n == 0 {
			t.Errorf("%s = %d %v", q, n, err)
		}
	}
	// Org B's owner still sees only org B, even the instance admin's view of it.
	for _, e := range s.must(http.StatusOK, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/orgs/%d/audit-events?limit=100", orgB), nil)).body["events"].([]any) {
		if m := e.(map[string]any); m["org_id"] != float64(orgB) {
			t.Errorf("org B audit log shows %v", m)
		}
	}
	for name, c := range map[string]cred{"session": b, "pat": bPAT} {
		for _, sites := range [][]uint32{{siteA}, {siteBRow.ID, siteA}} {
			if r := s.do(c, http.MethodPost, "/api/v1/query", map[string]any{"site_ids": sites, "from": today, "to": today, "metrics": []string{"visitors"}}); r.code != http.StatusNotFound {
				t.Errorf("isolation: query %v as B %s = %d, want 404", sites, name, r.code)
			}
		}
	}
	s.must(http.StatusNotFound, s.do(b, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "x", "scopes": []string{"stats:read"}}))
	// Segment routes without a path id take the site from the query or body.
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/segments?site_id=%d", siteA), nil))
	s.must(http.StatusNotFound, s.do(bPAT, http.MethodPost, "/api/v1/segments", map[string]any{"site_id": siteA, "name": "x", "filter": "country==DE", "visibility": "private"}))
	// Site network and domain check: sites and orgs come from the query string.
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/own-website-traffic?site_ids=%d&from=%s&to=%s", siteA, today, today), nil))
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/own-website-traffic?site_ids=%d,%d&from=%s&to=%s", siteBRow.ID, siteA, today, today), nil))
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/site-domain-check?domain=x.a.example&org_id=%d", orgA), nil))
	s.must(http.StatusNotFound, s.do(b, http.MethodGet, fmt.Sprintf("/api/v1/journeys?site_id=%d&from=%s&to=%s", groupA, today, today), nil))
	isolationExtra(t, s, isolationFixture{orgA: orgA, orgB: orgB, siteA: siteA, siteB: siteBRow.ID, adminA: adminID, channelA: channelID,
		segmentA: segment, today: today, b: b, bPAT: bPAT, kpiWidget: kpiWidget, alertBody: alertBody, reportBody: reportBody,
		intact: map[string]int64{"sites": int64(siteA), "goals": goal, "segments": segment, "dashboards": dashboard, "dashboard_shares": dashShare,
			"funnels": funnelA, "annotations": annotationA, "custom_reports": reportA, "alerts": alertID, "scheduled_reports": reportID,
			"notification_channels": channelID, "service_accounts": sa, "invitations": invID}})

	// --- Session-only (§12.4): a PAT with matching scopes cannot touch accounts, credentials or policies.
	saB := s.must(http.StatusCreated, s.do(b, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/service-accounts", orgB), map[string]any{"name": "b-ci", "role": "viewer"})).num("id")
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/me/passkeys/options", nil},
		{http.MethodPatch, "/api/v1/me", map[string]any{"name": "x"}},
		{http.MethodPatch, "/api/v1/me/preferences", map[string]any{"nav_groups": map[string]bool{"shop:traffic": false}}},
		{http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgB, "name": "x", "scopes": []string{"stats:read"}}},
		{http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/service-accounts/%d/tokens", orgB, saB), map[string]any{"name": "x", "scopes": []string{"stats:read"}}},
		{http.MethodPut, fmt.Sprintf("/api/v1/orgs/%d/policies", orgB), bodies["updatePolicies"]},
		{http.MethodDelete, fmt.Sprintf("/api/v1/sites/%d", siteBRow.ID), map[string]any{"confirm_name": siteBRow.Name}},
	} {
		if r := s.do(bPAT, c.method, c.path, c.body); r.code != http.StatusForbidden || r.str("type") != "session_required" {
			t.Errorf("session-only %s %s with PAT = %d %s", c.method, c.path, r.code, r.raw)
		}
	}

	// --- Credential intersection (§12.4): downgrade -> 403, removal -> 401, org MFA -> 403 mfa_required.
	s.member("carl@a.example", orgA, authz.RoleAnalyst)
	carl := cred{cookie: s.login("carl@a.example")}
	carlPAT := cred{bearer: s.must(http.StatusCreated, s.do(carl, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": orgA, "name": "c",
		"scopes": []string{"stats:read", "goals:write"}})).str("token")}
	goalPath := fmt.Sprintf("/api/v1/sites/%d/goals", siteA)
	s.must(http.StatusCreated, s.do(carlPAT, http.MethodPost, goalPath, map[string]any{"name": "c1", "match_type": "event_name", "match_value": "c1"}))
	carlID := s.must(http.StatusOK, s.do(carl, http.MethodGet, "/api/v1/me", nil)).body["user"].(map[string]any)["id"].(float64)
	memberPath := fmt.Sprintf("/api/v1/orgs/%d/members/%d", orgA, int64(carlID))
	s.must(http.StatusNoContent, s.do(a, http.MethodPatch, memberPath, map[string]any{"role": "viewer"}))
	if r := s.do(carlPAT, http.MethodPost, goalPath, map[string]any{"name": "c2", "match_type": "event_name", "match_value": "c2"}); r.code != http.StatusForbidden {
		t.Errorf("downgraded user's PAT = %d %s, want 403", r.code, r.raw)
	}
	s.must(http.StatusOK, s.do(carlPAT, http.MethodPost, "/api/v1/query", q)) // still a viewer
	s.member("dora@a.example", orgA, authz.RoleViewer)
	doraPAT := cred{bearer: s.must(http.StatusCreated, s.do(cred{cookie: s.login("dora@a.example")}, http.MethodPost, "/api/v1/me/tokens",
		map[string]any{"org_id": orgA, "name": "d", "scopes": []string{"stats:read"}})).str("token")}
	s.must(http.StatusOK, s.do(a, http.MethodDelete, memberPath, nil))
	s.must(http.StatusUnauthorized, s.do(carlPAT, http.MethodPost, "/api/v1/query", q))
	policyPath := fmt.Sprintf("/api/v1/orgs/%d/policies", orgA)
	pol := s.must(http.StatusOK, s.do(a, http.MethodGet, policyPath, nil)).body
	pol["mfa_required"] = true
	s.must(http.StatusOK, s.do(a, http.MethodPut, policyPath, pol))
	if r := s.do(doraPAT, http.MethodPost, "/api/v1/query", q); r.code != http.StatusForbidden || r.str("type") != "mfa_required" {
		t.Errorf("PAT of a member without MFA after org MFA = %d %s", r.code, r.raw)
	}
	s.must(http.StatusOK, s.do(pat, http.MethodPost, "/api/v1/query", q)) // admin has TOTP
	pol["mfa_required"] = false
	s.must(http.StatusOK, s.do(a, http.MethodPut, policyPath, pol))
	sat := cred{bearer: s.must(http.StatusCreated, s.do(a, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/service-accounts/%d/tokens", orgA, sa),
		map[string]any{"name": "mcp", "scopes": []string{"stats:read"}})).str("token")}
	mcpPolicyEndToEnd(t, s, a, pat, sat, policyPath, pol)
	agentSupervisionEndToEnd(t, s, a, orgA)

	// --- Per-org idle timeout (§5.5): inactivity in org A beyond its idle minutes -> 401 reauth_required there only.
	pol["session_idle_minutes"] = 15
	s.must(http.StatusOK, s.do(a, http.MethodPut, policyPath, pol))
	s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", siteA), nil)) // records activity in org A
	s.exec(`UPDATE session_org_activity SET last_seen_at = now() - interval '20 minutes'`)
	if r := s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", siteA), nil); r.code != http.StatusUnauthorized || r.str("type") != "reauth_required" {
		t.Errorf("idle org session = %d %s", r.code, r.raw)
	}
	s.must(http.StatusOK, s.do(a, http.MethodGet, "/api/v1/me", nil)) // the session itself is still valid
	a = cred{cookie: s.must(http.StatusOK, s.do(a, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw, "code": s.code(secret)})).session()}
	s.must(http.StatusOK, s.do(a, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", siteA), nil))

	// --- Account recovery (§12.4).
	// A copied-link invitation (no SMTP) creates the account unverified; another org's invitation then needs verification.
	tok := inviteURL[strings.Index(inviteURL, "token=")+6:]
	s.must(http.StatusOK, s.do(anon, http.MethodGet, "/api/v1/invitations/"+tok, nil))
	r = s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/invitations/"+tok+"/accept", map[string]any{"name": "Nina", "password": pw}))
	nina := cred{cookie: r.session()}
	if s.must(http.StatusOK, s.do(nina, http.MethodGet, "/api/v1/me", nil)).body["user"].(map[string]any)["email_verified"] != false {
		t.Error("copied-link invitation verified the address")
	}
	invB := s.must(http.StatusCreated, s.do(b, http.MethodPost, fmt.Sprintf("/api/v1/orgs/%d/invitations", orgB), map[string]any{"email": "new@a.example", "role": "viewer"}))
	tokB := invB.str("invite_url")
	tokB = tokB[strings.Index(tokB, "token=")+6:]
	if r := s.do(nina, http.MethodPost, "/api/v1/invitations/"+tokB+"/accept", map[string]any{}); r.code != http.StatusForbidden || r.str("type") != "email_not_verified" {
		t.Errorf("second-org invitation with unverified email = %d %s", r.code, r.raw)
	}
	s.must(http.StatusNotFound, s.do(anon, http.MethodPost, "/api/v1/invitations/"+tok+"/accept", map[string]any{"password": pw})) // used
	// A reset keeps the second factor: password reset of the TOTP admin, then login still asks for the code.
	resetTok, purpose, err := s.svc.RecoveryLink(s.ctx, adminID)
	if err != nil || purpose != iam.LinkPasswordReset {
		t.Fatal(purpose, err)
	}
	newPW := "another long passphrase here"
	s.must(http.StatusNoContent, s.do(anon, http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": resetTok, "password": newPW}))
	s.must(http.StatusBadRequest, s.do(anon, http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": resetTok, "password": newPW}))
	s.must(http.StatusUnauthorized, s.do(a, http.MethodGet, "/api/v1/me", nil))     // reset signs out everywhere
	s.must(http.StatusUnauthorized, s.do(pat, http.MethodPost, "/api/v1/query", q)) // and revokes PATs of the last 24 h
	r = s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": newPW}))
	if r.str("status") != "second_factor_required" || r.session() != "" {
		t.Errorf("login after reset skipped the second factor: %s", r.raw)
	}
	// Recovery code instead of TOTP.
	r = s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": r.str("attempt_token"),
		"method": "recovery_code", "code": recovery[0]}))
	if r.session() == "" {
		t.Fatal("recovery code login gave no session")
	}
	// Second-factor lockout per account across attempts: 10 failures per hour.
	for range 2 {
		at := s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": newPW})).str("attempt_token")
		for range 5 {
			s.do(anon, http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": at, "code": "000000"})
		}
	}
	at := s.must(http.StatusOK, s.do(anon, http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "admin@a.example", "password": newPW})).str("attempt_token")
	if r := s.do(anon, http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": at, "code": s.code(secret)}); r.code != http.StatusTooManyRequests || r.header.Get("Retry-After") == "" {
		t.Errorf("second factor after 10 failures = %d %s", r.code, r.raw)
	}

	// --- Audit (§4.8): partitions ahead and the events of this test.
	var parts int
	if err := s.db.Pool.QueryRow(s.ctx, `SELECT count(*) FROM pg_inherits WHERE inhparent = 'audit_events'::regclass`).Scan(&parts); err != nil || parts < 3 {
		t.Errorf("audit partitions = %d (%v), want >= 3", parts, err)
	}
	for _, action := range []string{"instance.setup", "auth.login", "auth.login_totp", "mfa.totp_enabled", "token.created", "auth.reauth",
		"service_account.created", "invitation.created", "invitation.accepted", "member.role_changed", "member.removed", "policy.changed",
		"auth.password_reset", "auth.login_recovery_code", "authz.denied"} {
		var n int
		if err := s.db.Pool.QueryRow(s.ctx, `SELECT count(*) FROM audit_events WHERE action = $1`, action).Scan(&n); err != nil || n == 0 {
			t.Errorf("no audit event %s (%v)", action, err)
		}
	}
	var failed int
	_ = s.db.Pool.QueryRow(s.ctx, `SELECT count(*) FROM audit_events WHERE action = 'auth.login' AND outcome = 'failure' AND ip IS NOT NULL`).Scan(&failed)
	if failed == 0 {
		t.Error("failed logins are not audited with the client address")
	}
}
