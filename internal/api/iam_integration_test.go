//go:build integration

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/mcpserver"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// fakeMail records messages instead of sending them.
type fakeMail struct {
	mu   sync.Mutex
	got  []mail.Message
	fail bool // Send errors (SMTP down)
}

func (f *fakeMail) Send(_ context.Context, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("smtp down")
	}
	f.got = append(f.got, m)
	return nil
}

var linkRE = regexp.MustCompile(`token=([A-Za-z0-9_-]+)`)

// last returns the token of the latest message of kind to addr ("" if none).
func (f *fakeMail) last(kind, to string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.got) - 1; i >= 0; i-- {
		if m := f.got[i]; m.Kind == kind && m.To == to {
			if t := linkRE.FindStringSubmatch(m.Body); t != nil {
				return t[1]
			}
			return "-"
		}
	}
	return ""
}

func (f *fakeMail) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.got) }

// waitCount waits until at least n mails were sent (mails sent in the background, e.g. password resets).
func (f *fakeMail) waitCount(n int) {
	for deadline := time.Now().Add(5 * time.Second); f.count() < n && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
}

type harness struct {
	t    *testing.T
	ctx  context.Context
	api  humatest.TestAPI
	db   *postgres.DB
	svc  *iam.Service
	mail *fakeMail
	org  uint32
	site uint32
}

const pw = "correct horse battery staple"

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := authz.System(t.Context()) // seeding and checks act as the operator (every org, row-level security)
	ctr, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("adnek"), tcpostgres.WithUsername("adnek"), tcpostgres.WithPassword("adnek"),
		tcpostgres.BasicWaitStrategies())
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	svc, err := iam.New(db, iam.Config{SecretKey: bytes.Repeat([]byte{7}, 32), RPID: "adnek.test", RPOrigins: []string{"https://adnek.test"}})
	if err != nil {
		t.Fatal(err)
	}
	// A pasted URL becomes the bare host, as for every other site (ARCH-5).
	res, err := svc.BootstrapAdmin(ctx, iam.Bootstrap{Email: "owner@a.example", Password: pw, OrgName: "Org A", SiteName: "Site A", Domain: "https://A.example/"})
	if err != nil {
		t.Fatal(err)
	}
	if s, err := db.SitesByIDs(ctx, []uint32{res.SiteID}); err != nil || len(s) != 1 || s[0].Domain != "a.example" {
		t.Fatalf("bootstrap site = %+v, %v; want domain a.example", s, err)
	}
	sealer, err := iam.NewSealer(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, ctx: ctx, db: db, svc: svc, mail: &fakeMail{}, org: res.OrgIDs[0], site: res.SiteID}
	h.api = humatest.Wrap(t, api.Register(http.NewServeMux(), api.Options{
		Sites: db, Names: db, ResourceOrgs: db, Auth: auth.New(svc, nil), IAM: svc, Audit: &audit.Writer{Store: db}, Mail: h.mail,
		BaseURL: "https://adnek.test", Version: "test", AuditLog: db, OAuthGrants: db,
		Export: &export.Service{Store: db, Sealer: sealer},
		Goals:  db, Segments: db, SiteWriter: db, CustomReports: db, Privacy: db, Approvals: db, Requesters: tokenRequesters{svc},
		Replan: mcpserver.Replanner(replanOptions(db, svc)), // approvals_integration_test.go
		// what approved MCP changes run against (configtools_integration_test.go)
		Catalog: semantic.DefaultCatalog(), Dashboards: db, Funnels: db, CalcMetrics: db, Tracking: db, SiteKeys: db, Notify: notifier(db),
	}))
	return h
}

// c is a credential: a session cookie or a bearer token.
type c string

func (h *harness) do(cr c, method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	var args []any
	switch {
	case strings.HasPrefix(string(cr), "adk"):
		args = append(args, "Authorization: Bearer "+string(cr))
	case cr != "":
		args = append(args, "Cookie: "+auth.CookieName+"="+string(cr))
	}
	if body != nil {
		args = append(args, body)
	}
	return h.api.Do(method, path, args...)
}

// expect asserts the status and returns the decoded body.
func (h *harness) expect(want int, r *httptest.ResponseRecorder) map[string]any {
	h.t.Helper()
	if r.Code != want {
		h.t.Fatalf("status = %d, want %d: %s", r.Code, want, r.Body)
	}
	var m map[string]any
	_ = json.Unmarshal(r.Body.Bytes(), &m)
	return m
}

var cookieRE = regexp.MustCompile(auth.CookieName + `=([^;]+)`)

func session(r *httptest.ResponseRecorder) c {
	if m := cookieRE.FindStringSubmatch(r.Header().Get("Set-Cookie")); m != nil {
		return c(m[1])
	}
	return ""
}

func (h *harness) login(email string) c {
	h.t.Helper()
	r := h.do("", http.MethodPost, "/api/v1/auth/login", map[string]any{"email": email, "password": pw})
	h.expect(http.StatusOK, r)
	if session(r) == "" {
		h.t.Fatalf("no session for %s: %s", email, r.Body)
	}
	return session(r)
}

func (h *harness) member(email string, role authz.OrgRole, verified bool) (iam.User, c) {
	h.t.Helper()
	u, err := h.svc.CreateUser(h.ctx, iam.NewUser{Email: email, Password: pw, Verified: verified})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.svc.AddMember(h.ctx, authz.Principal{Kind: authz.KindSystem}, h.org, u.ID, authz.Membership{Role: role}); err != nil {
		h.t.Fatal(err)
	}
	return u, h.login(email)
}

func (h *harness) orgPath(format string, a ...any) string {
	return fmt.Sprintf("/api/v1/orgs/%d"+format, append([]any{h.org}, a...)...)
}

func code(t *testing.T, secret string) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	return iam.TOTPCode(key, time.Now().Unix()/30)
}

// TestIAMHandlers exercises every user management endpoint through humatest with a real iam.Service on Postgres,
// including the negative cases (401/403/404/409/422/429 and the §6.6 problem types).
func TestIAMHandlers(t *testing.T) {
	h := newHarness(t)
	owner := h.login("owner@a.example")

	t.Run("setup and capabilities", func(t *testing.T) {
		m := h.expect(http.StatusOK, h.do("", http.MethodGet, "/api/v1/auth/setup", nil))
		if m["setup_required"] != false || m["email"] != true || m["passkeys"] != true || m["totp"] != true {
			t.Errorf("setup status = %v", m)
		}
		h.expect(http.StatusNotFound, h.do("", http.MethodPost, "/api/v1/auth/setup", map[string]any{"token": "x", "email": "a@b.example", "password": pw}))
		h.expect(http.StatusUnauthorized, h.do("", http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "owner@a.example", "password": "nope nope nope nope"}))
		h.expect(http.StatusUnauthorized, h.do("", http.MethodPost, "/api/v1/auth/login/mfa", map[string]any{"attempt_token": "x", "code": "123456"}))
		h.expect(http.StatusUnauthorized, h.do("", http.MethodGet, "/api/v1/me", nil))
		h.expect(http.StatusUnauthorized, h.do("not-a-session", http.MethodGet, "/api/v1/me", nil))
		roles := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/roles", nil))["roles"].([]any)
		if len(roles) != 9 {
			t.Errorf("roles = %d", len(roles))
		}
	})

	t.Run("password reset and email verification", func(t *testing.T) {
		before := h.mail.count()
		h.expect(http.StatusAccepted, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", map[string]any{"email": "nobody@a.example"}))
		if h.mail.count() != before {
			t.Error("reset mail for an unknown address")
		}
		h.expect(http.StatusAccepted, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", map[string]any{"email": "Owner@A.example"}))
		h.mail.waitCount(before + 1) // sent in the background (API-2)
		tok := h.mail.last("reset", "owner@a.example")
		if tok == "" {
			t.Fatal("no reset mail")
		}
		h.expect(http.StatusUnprocessableEntity, h.do("", http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": tok, "password": "short"}))
		h.expect(http.StatusNoContent, h.do("", http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": tok, "password": pw}))
		h.expect(http.StatusBadRequest, h.do("", http.MethodPost, "/api/v1/auth/password/reset", map[string]any{"token": tok, "password": pw}))
		h.expect(http.StatusUnauthorized, h.do(owner, http.MethodGet, "/api/v1/me", nil)) // reset signs out everywhere
		if h.mail.last("security", "owner@a.example") == "" {
			t.Error("no security notice after the reset")
		}
		sent := h.mail.count()
		for range 3 { // 3 per address per hour, then silently dropped
			h.expect(http.StatusAccepted, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", map[string]any{"email": "owner@a.example"}))
		}
		h.mail.waitCount(sent + 3)
		n := h.mail.count()
		h.expect(http.StatusAccepted, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", map[string]any{"email": "owner@a.example"}))
		if h.mail.count() != n {
			t.Error("reset mails are not rate limited")
		}
		owner = h.login("owner@a.example")

		_, uv := h.member("unverified@a.example", authz.RoleViewer, false)
		h.expect(http.StatusAccepted, h.do(uv, http.MethodPost, "/api/v1/me/email-verification", nil))
		vt := h.mail.last("verify", "unverified@a.example")
		h.expect(http.StatusNoContent, h.do("", http.MethodPost, "/api/v1/auth/email/verify", map[string]any{"token": vt}))
		h.expect(http.StatusBadRequest, h.do("", http.MethodPost, "/api/v1/auth/email/verify", map[string]any{"token": vt}))
		if u := h.expect(http.StatusOK, h.do(uv, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any); u["email_verified"] != true {
			t.Errorf("not verified: %v", u)
		}
	})

	t.Run("profile, password, sessions", func(t *testing.T) {
		u, s1 := h.member("pat@a.example", authz.RoleAnalyst, true)
		s2 := h.login("pat@a.example")
		m := h.expect(http.StatusOK, h.do(s1, http.MethodPatch, "/api/v1/me", map[string]any{"name": "Pat", "locale": "de"}))
		if m["user"].(map[string]any)["name"] != "Pat" || m["orgs"].([]any)[0].(map[string]any)["role"] != "analyst" {
			t.Errorf("patch me = %v", m)
		}
		h.expect(http.StatusUnprocessableEntity, h.do(s1, http.MethodPatch, "/api/v1/me", map[string]any{"locale": "German"}))
		list := h.expect(http.StatusOK, h.do(s1, http.MethodGet, "/api/v1/me/sessions", nil))["sessions"].([]any)
		if len(list) != 2 {
			t.Fatalf("sessions = %v", list)
		}
		h.expect(http.StatusUnprocessableEntity, h.do(s1, http.MethodPost, "/api/v1/me/password", map[string]any{"password": "too short"}))
		h.expect(http.StatusNoContent, h.do(s1, http.MethodPost, "/api/v1/me/password", map[string]any{"password": pw + "!"}))
		h.expect(http.StatusUnauthorized, h.do(s2, http.MethodGet, "/api/v1/me", nil)) // password change signs out the others
		h.expect(http.StatusOK, h.do(s1, http.MethodGet, "/api/v1/me", nil))
		h.expect(http.StatusNotFound, h.do(s1, http.MethodDelete, "/api/v1/me/sessions/999999", nil))
		h.expect(http.StatusNoContent, h.do(s1, http.MethodDelete, "/api/v1/me/sessions", nil))
		ss, _ := h.svc.ListSessions(h.ctx, u.ID)
		h.expect(http.StatusNoContent, h.do(s1, http.MethodDelete, fmt.Sprintf("/api/v1/me/sessions/%d", ss[0].ID), nil))
		h.expect(http.StatusUnauthorized, h.do(s1, http.MethodGet, "/api/v1/me", nil))
	})

	t.Run("totp, recovery codes, passkeys", func(t *testing.T) {
		_, s := h.member("mfa@a.example", authz.RoleViewer, true)
		secret := h.expect(http.StatusOK, h.do(s, http.MethodPost, "/api/v1/me/totp", nil))["secret"].(string)
		h.expect(http.StatusUnauthorized, h.do(s, http.MethodPost, "/api/v1/me/totp/confirm", map[string]any{"secret": secret, "code": "000000"}))
		r := h.do(s, http.MethodPost, "/api/v1/me/totp/confirm", map[string]any{"secret": secret, "code": code(t, secret)})
		if len(h.expect(http.StatusOK, r)["recovery_codes"].([]any)) != 10 {
			t.Fatal("no recovery codes")
		}
		s = session(r)
		h.expect(http.StatusOK, h.do(s, http.MethodPost, "/api/v1/me/recovery-codes", nil))
		h.expect(http.StatusNoContent, h.do(s, http.MethodDelete, "/api/v1/me/totp", nil))
		if h.expect(http.StatusOK, h.do(s, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any)["totp"] != false {
			t.Error("totp still on")
		}
		if l := h.expect(http.StatusOK, h.do(s, http.MethodGet, "/api/v1/me/passkeys", nil))["passkeys"].([]any); len(l) != 0 {
			t.Errorf("passkeys = %v", l)
		}
		o := h.expect(http.StatusOK, h.do(s, http.MethodPost, "/api/v1/me/passkeys/options", nil))
		if !strings.Contains(fmt.Sprint(o["options"]), "challenge") || o["state"] == "" {
			t.Errorf("registration options = %v", o)
		}
		h.expect(http.StatusUnauthorized, h.do(s, http.MethodPost, "/api/v1/me/passkeys", map[string]any{"state": "garbage", "credential": map[string]any{}, "name": "k"}))
		h.expect(http.StatusUnprocessableEntity, h.do(s, http.MethodPost, "/api/v1/me/passkeys", map[string]any{"state": o["state"], "credential": map[string]any{"id": 1}, "name": "k"}))
		h.expect(http.StatusNotFound, h.do(s, http.MethodDelete, "/api/v1/me/passkeys/999", nil))
		lo := h.expect(http.StatusOK, h.do("", http.MethodPost, "/api/v1/auth/passkey/options", nil))
		h.expect(http.StatusUnprocessableEntity, h.do("", http.MethodPost, "/api/v1/auth/passkey/verify", map[string]any{"state": lo["state"], "credential": map[string]any{}}))
		h.expect(http.StatusUnauthorized, h.do("", http.MethodPost, "/api/v1/auth/passkey/verify", map[string]any{"state": "garbage", "credential": map[string]any{}}))
		// Step-up: a sign-in older than 10 minutes needs /auth/reauth.
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if m := h.expect(http.StatusUnauthorized, h.do(s, http.MethodPost, "/api/v1/me/totp", nil)); m["type"] != "reauth_required" {
			t.Errorf("stale step-up = %v", m)
		}
		h.expect(http.StatusUnauthorized, h.do(s, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": "wrong wrong wrong"}))
		s = session(h.do(s, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
		h.expect(http.StatusOK, h.do(s, http.MethodPost, "/api/v1/me/totp", nil))
		owner = session(h.do(owner, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
	})

	var patID float64
	t.Run("personal tokens", func(t *testing.T) {
		_, viewer := h.member("tok@a.example", authz.RoleViewer, true)
		path := "/api/v1/me/tokens"
		h.expect(http.StatusForbidden, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"goals:write"}}))
		h.expect(http.StatusUnprocessableEntity, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"root"}}))
		h.expect(http.StatusUnprocessableEntity, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"stats:read"}, "expires_in_days": 400}))
		h.expect(http.StatusNotFound, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": 999, "name": "t", "scopes": []string{"stats:read"}}))
		h.expect(http.StatusNotFound, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"stats:read"}, "site_ids": []int{999}}))
		// An empty list would be stored as NULL (all sites), the opposite of a restriction.
		h.expect(http.StatusUnprocessableEntity, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"stats:read"}, "site_ids": []int{}}))
		m := h.expect(http.StatusCreated, h.do(viewer, http.MethodPost, path, map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"stats:read"}, "site_ids": []uint32{h.site}}))
		tok := c(m["token"].(string))
		patID = m["id"].(float64)
		if !strings.HasPrefix(string(tok), "adkp_") || m["display"] != "adkp_…"+string(tok[len(tok)-4:]) {
			t.Errorf("token = %v", m)
		}
		me := h.expect(http.StatusOK, h.do(tok, http.MethodGet, "/api/v1/me", nil))
		if me["token_name"] != "t" || me["credential_type"] != "personal_token" {
			t.Errorf("me with PAT = %v", me)
		}
		h.expect(http.StatusOK, h.do(tok, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d", h.site), nil))
		if l := h.expect(http.StatusOK, h.do(viewer, http.MethodGet, path, nil))["tokens"].([]any); len(l) != 1 {
			t.Errorf("tokens = %v", l)
		}
		// MCP restrictions: listed with the token, replaced by PATCH (by its owner only, validated, step-up).
		tp := path + fmt.Sprintf("/%d", int64(patID))
		h.expect(http.StatusUnprocessableEntity, h.do(viewer, http.MethodPatch, tp, map[string]any{"restrictions": map[string]any{"deny_classes": []string{"aggregate"}}}))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPatch, tp, map[string]any{"restrictions": map[string]any{}}))
		m = h.expect(http.StatusOK, h.do(viewer, http.MethodPatch, tp, map[string]any{"restrictions": map[string]any{"toolsets": []string{"reporting"},
			"deny_classes": []string{"commerce"}, "write_mode": "read", "max_range_days": 31, "limits": map[string]any{"per_min": 10}}}))
		if r := fmt.Sprint(m["restrictions"]); r != "map[deny_classes:[commerce] limits:map[per_min:10] max_range_days:31 toolsets:[reporting] write_mode:read]" {
			t.Errorf("restrictions = %s", r)
		}
		if l := h.expect(http.StatusOK, h.do(viewer, http.MethodGet, path, nil))["tokens"].([]any); fmt.Sprint(l[0].(map[string]any)["restrictions"]) != fmt.Sprint(m["restrictions"]) {
			t.Errorf("listed restrictions = %v", l[0])
		}
		// Org-wide token management.
		h.expect(http.StatusForbidden, h.do(viewer, http.MethodGet, h.orgPath("/tokens"), nil))
		if l := h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/tokens"), nil))["tokens"].([]any); len(l) != 1 {
			t.Errorf("org tokens = %v", l)
		}
		h.expect(http.StatusNotFound, h.do(owner, http.MethodDelete, path+fmt.Sprintf("/%d", int64(patID)), nil)) // not the owner's PAT
		h.expect(http.StatusNoContent, h.do(viewer, http.MethodDelete, path+fmt.Sprintf("/%d", int64(patID)), nil))
		h.expect(http.StatusNotFound, h.do(viewer, http.MethodDelete, path+fmt.Sprintf("/%d", int64(patID)), nil))
		h.expect(http.StatusUnauthorized, h.do(tok, http.MethodGet, "/api/v1/me", nil))
	})

	t.Run("members, site grants, policies", func(t *testing.T) {
		admin, adminS := h.member("admin@a.example", authz.RoleAdmin, true)
		v, viewerS := h.member("view@a.example", authz.RoleViewer, true)
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodGet, h.orgPath("/members"), nil))
		if l := h.expect(http.StatusOK, h.do(adminS, http.MethodGet, h.orgPath("/members"), nil))["members"].([]any); len(l) < 3 {
			t.Errorf("members = %v", l)
		}
		vp := h.orgPath("/members/%d", v.ID)
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, vp, map[string]any{"role": "god"}))
		if m := h.expect(http.StatusForbidden, h.do(adminS, http.MethodPatch, vp, map[string]any{"role": "owner"})); m["type"] != "forbidden" {
			t.Errorf("admin making an owner = %v", m)
		}
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodPatch, vp, map[string]any{"role": "analyst", "visitor_data": true}))
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, vp, map[string]any{"role": "member", "visitor_data": true}))
		ownerID := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any)["id"].(float64)
		if m := h.expect(http.StatusConflict, h.do(owner, http.MethodPatch, h.orgPath("/members/%d", int64(ownerID)), map[string]any{"role": "admin"})); m["type"] != "last_owner" {
			t.Errorf("last owner demotion = %v", m)
		}
		h.expect(http.StatusForbidden, h.do(adminS, http.MethodDelete, h.orgPath("/members/%d", int64(ownerID)), nil))
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodPatch, h.orgPath("/members/999999"), map[string]any{"role": "viewer"}))
		// Site grants.
		gp := h.orgPath("/members/%d/sites/%d", v.ID, h.site)
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodPut, h.orgPath("/members/%d/sites/999", v.ID), map[string]any{"role": "viewer"}))
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPut, gp, map[string]any{"role": "owner"}))
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodPut, gp, map[string]any{"role": "site_admin"}))
		for _, m := range h.expect(http.StatusOK, h.do(adminS, http.MethodGet, h.orgPath("/members"), nil))["members"].([]any) {
			if mm := m.(map[string]any); mm["user_id"] == float64(v.ID) && fmt.Sprint(mm["site_grants"]) != fmt.Sprintf("[map[role:site_admin site_id:%d visitor_data:false]]", h.site) {
				t.Errorf("member site grants = %v", mm["site_grants"])
			}
		}
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodDelete, gp, nil))
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodDelete, gp, nil))
		// Policies: readable by members, changeable by owners only.
		pp := h.orgPath("/policies")
		pol := h.expect(http.StatusOK, h.do(viewerS, http.MethodGet, pp, nil))
		h.expect(http.StatusForbidden, h.do(adminS, http.MethodPut, pp, pol))
		pol["session_idle_minutes"] = 5
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPut, pp, pol))
		pol["session_idle_minutes"], pol["token_max_days"] = 60, 30
		if m := h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol)); m["token_max_days"] != 30.0 {
			t.Errorf("policy = %v", m)
		}
		// The MCP scope ceiling: [stats:read] for a new org, stored without duplicates, unknown permissions refused,
		// omitted = unchanged; like mcp_enabled it needs the owner's step-up.
		if c := fmt.Sprint(pol["mcp_scope_ceiling"]); c != "[stats:read]" {
			t.Errorf("new org ceiling = %s", c)
		}
		pol["mcp_scope_ceiling"] = []string{"visits:read", "config:write", "visits:read"}
		if m := h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol)); fmt.Sprint(m["mcp_scope_ceiling"]) != "[visits:read config:write]" {
			t.Errorf("ceiling = %v", m)
		}
		pol["mcp_scope_ceiling"] = []string{"bogus:perm"}
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPut, pp, pol))
		delete(pol, "mcp_scope_ceiling")
		if m := h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol)); fmt.Sprint(m["mcp_scope_ceiling"]) != "[visits:read config:write]" {
			t.Errorf("ceiling omitted = %v", m)
		}
		// Denied data classes: none for a new org, stored sorted without duplicates, unknown ones refused, omitted = unchanged.
		if c := fmt.Sprint(pol["mcp_deny_classes"]); c != "[]" {
			t.Errorf("new org deny classes = %s", c)
		}
		pol["mcp_deny_classes"] = []string{"error_text", "commerce", "error_text"}
		if m := h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol)); fmt.Sprint(m["mcp_deny_classes"]) != "[commerce error_text]" {
			t.Errorf("deny classes = %v", m)
		}
		pol["mcp_deny_classes"] = []string{"aggregate"}
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPut, pp, pol))
		delete(pol, "mcp_deny_classes")
		if m := h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol)); fmt.Sprint(m["mcp_deny_classes"]) != "[commerce error_text]" {
			t.Errorf("deny classes omitted = %v", m)
		}
		h.expect(http.StatusForbidden, h.do(adminS, http.MethodPut, pp, pol))
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		pol["mcp_scope_ceiling"], pol["mcp_enabled"] = []string{"stats:read"}, false
		if m := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPut, pp, pol)); m["type"] != "reauth_required" {
			t.Errorf("policy change with a stale session = %v", m)
		}
		owner = session(h.do(owner, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
		pol["mcp_enabled"] = true
		h.expect(http.StatusOK, h.do(owner, http.MethodPut, pp, pol))
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now()`); err != nil { // the other sessions below
			t.Fatal(err)
		}
		// Service accounts created by the admin are disabled when the admin is removed (or reassigned).
		sa := h.expect(http.StatusCreated, h.do(adminS, http.MethodPost, h.orgPath("/service-accounts"), map[string]any{"name": "bot", "role": "viewer"}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodDelete, h.orgPath("/members/%d?reassign_to=%d", admin.ID, v.ID), nil))
		rm := h.expect(http.StatusOK, h.do(owner, http.MethodDelete, h.orgPath("/members/%d", admin.ID), nil))
		if rm["service_accounts_action"] != "disabled" || len(rm["service_accounts"].([]any)) != 1 || rm["service_accounts"].([]any)[0] != sa["id"] {
			t.Errorf("removal = %v", rm)
		}
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodGet, h.orgPath("/members"), nil)) // session stays, membership gone
	})

	t.Run("invitations", func(t *testing.T) {
		_, viewerS := h.member("inv-viewer@a.example", authz.RoleViewer, true)
		ip := h.orgPath("/invitations")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPost, ip, map[string]any{"email": "x@a.example", "role": "viewer"}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, ip, map[string]any{"email": "not an email", "role": "viewer"}))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPost, ip, map[string]any{"email": "x@a.example", "role": "viewer", "site_grants": []map[string]any{{"site_id": 999, "role": "viewer"}}}))
		m := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, map[string]any{"email": "New@a.example", "role": "analyst",
			"site_grants": []map[string]any{{"site_id": h.site, "role": "site_admin"}}}))
		if inv := m["invitation"].(map[string]any); inv["delivery"] != "email" || m["invite_url"] != nil {
			t.Errorf("SMTP invitation = %v", m)
		}
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, ip, map[string]any{"email": "new@a.example", "role": "viewer"}))
		if l := h.expect(http.StatusOK, h.do(owner, http.MethodGet, ip, nil))["invitations"].([]any); len(l) != 1 {
			t.Errorf("invitations = %v", l)
		}
		tok := h.mail.last("invite", "new@a.example")
		pv := h.expect(http.StatusOK, h.do("", http.MethodGet, "/api/v1/invitations/"+tok, nil))
		if pv["org_name"] != "Org A" || pv["role"] != "analyst" || pv["account_exists"] != false {
			t.Errorf("preview = %v", pv)
		}
		h.expect(http.StatusUnprocessableEntity, h.do("", http.MethodPost, "/api/v1/invitations/"+tok+"/accept", map[string]any{"password": "short"}))
		r := h.do("", http.MethodPost, "/api/v1/invitations/"+tok+"/accept", map[string]any{"name": "New", "password": pw})
		h.expect(http.StatusOK, r)
		me := h.expect(http.StatusOK, h.do(session(r), http.MethodGet, "/api/v1/me", nil))
		if me["user"].(map[string]any)["email_verified"] != true || me["orgs"].([]any)[0].(map[string]any)["role"] != "analyst" {
			t.Errorf("emailed invitation must verify: %v", me)
		}
		h.expect(http.StatusNotFound, h.do("", http.MethodGet, "/api/v1/invitations/"+tok, nil))
		h.expect(http.StatusNotFound, h.do("", http.MethodGet, "/api/v1/invitations/garbage", nil))
		other := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, map[string]any{"email": "later@a.example", "role": "viewer"}))
		id := int64(other["invitation"].(map[string]any)["id"].(float64))
		h.expect(http.StatusNoContent, h.do(owner, http.MethodDelete, h.orgPath("/invitations/%d", id), nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodDelete, h.orgPath("/invitations/%d", id), nil))
		// An invitation for an existing account needs a sign-in.
		h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, map[string]any{"email": "mfa@a.example", "role": "viewer"}))
		h.expect(http.StatusConflict, h.do("", http.MethodPost, "/api/v1/invitations/"+h.mail.last("invite", "mfa@a.example")+"/accept", map[string]any{"password": pw}))

		// SEC-08: an invitation whose email failed is not kept.
		before := len(h.expect(http.StatusOK, h.do(owner, http.MethodGet, ip, nil))["invitations"].([]any))
		h.mail.mu.Lock()
		h.mail.fail = true
		h.mail.mu.Unlock()
		h.expect(http.StatusServiceUnavailable, h.do(owner, http.MethodPost, ip, map[string]any{"email": "smtpdown@a.example", "role": "viewer"}))
		h.mail.mu.Lock()
		h.mail.fail = false
		h.mail.mu.Unlock()
		if n := len(h.expect(http.StatusOK, h.do(owner, http.MethodGet, ip, nil))["invitations"].([]any)); n != before {
			t.Errorf("undelivered invitation kept: %d invitations, want %d", n, before)
		}
		h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, map[string]any{"email": "smtpdown@a.example", "role": "viewer"}))

		// Resend: a new link replaces the old one; email or copy-link; members:manage up to one's own role; rate limited.
		re := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, map[string]any{"email": "again@a.example", "role": "admin"}))
		rid := int64(re["invitation"].(map[string]any)["id"].(float64))
		rp := h.orgPath("/invitations/%d/resend", rid)
		first := h.mail.last("invite", "again@a.example")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPost, rp, nil))
		_, analystS := h.member("inv-analyst@a.example", authz.RoleAnalyst, true)
		h.expect(http.StatusForbidden, h.do(analystS, http.MethodPost, rp, nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPost, h.orgPath("/invitations/999999/resend"), nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPost, fmt.Sprintf("/api/v1/orgs/999/invitations/%d/resend", rid), nil))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, rp, map[string]any{"delivery": "pigeon"}))
		m = h.expect(http.StatusOK, h.do(owner, http.MethodPost, rp, nil))
		second := h.mail.last("invite", "again@a.example")
		if m["invite_url"] != nil || m["invitation"].(map[string]any)["id"] != float64(rid) || second == first || second == "" {
			t.Errorf("emailed resend = %v (token changed: %v)", m, second != first)
		}
		h.expect(http.StatusNotFound, h.do("", http.MethodGet, "/api/v1/invitations/"+first, nil)) // old link revoked
		h.expect(http.StatusOK, h.do("", http.MethodGet, "/api/v1/invitations/"+second, nil))
		// SEC-01: with SMTP a copied link (which never verifies the address) is refused.
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, rp, map[string]any{"delivery": "link"}))
		h.expect(http.StatusOK, h.do("", http.MethodGet, "/api/v1/invitations/"+second, nil))
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, rp, nil))
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, rp, nil))
		if r := h.do(owner, http.MethodPost, rp, nil); r.Code != http.StatusTooManyRequests || r.Header().Get("Retry-After") == "" {
			t.Errorf("4th resend within an hour = %d %s", r.Code, r.Body)
		}

		// Inviting or resending an owner invitation is session only with step-up, like promoting to owner: a leaked
		// token must not plant an owner that outlives its revocation.
		_, owner2 := h.member("inv-owner2@a.example", authz.RoleOwner, true) // its token's events stay out of owner's audit trail
		pat := c(h.expect(http.StatusCreated, h.do(owner2, http.MethodPost, "/api/v1/me/tokens",
			map[string]any{"org_id": h.org, "name": "inv", "scopes": []string{"members:manage"}, "expires_in_days": 30}))["token"].(string))
		ownerInv := map[string]any{"email": "boss@a.example", "role": "owner"}
		if p := h.expect(http.StatusForbidden, h.do(pat, http.MethodPost, ip, ownerInv)); p["type"] != authz.ReasonSessionRequired {
			t.Errorf("owner invitation with a token = %v", p)
		}
		h.expect(http.StatusCreated, h.do(pat, http.MethodPost, ip, map[string]any{"email": "pat-viewer@a.example", "role": "viewer"}))
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if p := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPost, ip, ownerInv)); p["type"] != "reauth_required" {
			t.Errorf("owner invitation with a stale session = %v", p)
		}
		owner = session(h.do(owner, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
		oid := int64(h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ip, ownerInv))["invitation"].(map[string]any)["id"].(float64))
		orp := h.orgPath("/invitations/%d/resend", oid)
		if p := h.expect(http.StatusForbidden, h.do(pat, http.MethodPost, orp, nil)); p["type"] != authz.ReasonSessionRequired {
			t.Errorf("owner resend with a token = %v", p)
		}
		if _, err := h.db.Pool.Exec(h.ctx, `UPDATE sessions SET auth_time = now() - interval '1 hour'`); err != nil {
			t.Fatal(err)
		}
		if p := h.expect(http.StatusUnauthorized, h.do(owner, http.MethodPost, orp, nil)); p["type"] != "reauth_required" {
			t.Errorf("owner resend with a stale session = %v", p)
		}
		owner = session(h.do(owner, http.MethodPost, "/api/v1/auth/reauth", map[string]any{"password": pw}))
		h.expect(http.StatusOK, h.do(owner, http.MethodPost, orp, nil))
	})

	t.Run("service accounts and service tokens", func(t *testing.T) {
		_, viewerS := h.member("sa-viewer@a.example", authz.RoleViewer, true)
		sp := h.orgPath("/service-accounts")
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodGet, sp, nil))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, sp, map[string]any{"name": "x", "role": "owner"}))
		sa := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{"name": "deploy", "role": "analyst", "kind": "ci"}))
		h.expect(http.StatusConflict, h.do(owner, http.MethodPost, sp, map[string]any{"name": "deploy", "role": "viewer"}))
		id := int64(sa["id"].(float64))
		tp := h.orgPath("/service-accounts/%d/tokens", id)
		h.expect(http.StatusForbidden, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{"members:manage"}}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{"stats:read"}, "never_expires": true}))
		h.expect(http.StatusUnprocessableEntity, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{"stats:read"}, "site_ids": []int{}}))
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, tp, map[string]any{"name": "t", "scopes": []string{"stats:read", "goals:write"}, "expires_in_days": 30}))
		if !strings.HasPrefix(tok["token"].(string), "adks_") || tok["kind"] != "service" {
			t.Errorf("service token = %v", tok)
		}
		st := c(tok["token"].(string))
		if r := tok["restrictions"].(map[string]any); len(r) != 0 {
			t.Errorf("ci token restrictions = %v, want none", r)
		}
		// An agent account's tokens propose by default (MCP concept §6.3), also after their restrictions are replaced.
		var ownerID int64
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT id FROM users WHERE email = 'owner@a.example'`).Scan(&ownerID); err != nil {
			t.Fatal(err)
		}
		agent := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, sp, map[string]any{"name": "helper", "role": "analyst", "kind": "agent",
			"supervisor_user_id": ownerID}))
		ap := h.orgPath("/service-accounts/%d/tokens", int64(agent["id"].(float64)))
		at := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, ap, map[string]any{"name": "a", "scopes": []string{"stats:read"}, "expires_in_days": 30,
			"restrictions": map[string]any{"max_range_days": 90}}))
		if r := at["restrictions"].(map[string]any); r["write_mode"] != "propose" || r["max_range_days"] != 90.0 {
			t.Errorf("agent token restrictions = %v", r)
		}
		atp := fmt.Sprintf("%s/%d", ap, int64(at["id"].(float64)))
		h.expect(http.StatusForbidden, h.do(viewerS, http.MethodPatch, atp, map[string]any{"restrictions": map[string]any{}}))
		if r := h.expect(http.StatusOK, h.do(owner, http.MethodPatch, atp, map[string]any{"restrictions": map[string]any{}}))["restrictions"]; fmt.Sprint(r) != "map[write_mode:propose]" {
			t.Errorf("agent token after reset = %v", r)
		}
		if r := h.expect(http.StatusOK, h.do(owner, http.MethodPatch, atp, map[string]any{"restrictions": map[string]any{"write_mode": "direct"}}))["restrictions"]; fmt.Sprint(r) != "map[write_mode:direct]" {
			t.Errorf("agent token set to direct = %v", r)
		}
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%d/tokens/%d", id, int64(at["id"].(float64))), map[string]any{"restrictions": map[string]any{}}))
		// The service token creates a goal: authorization passed.
		h.expect(http.StatusCreated, h.do(st, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", h.site), map[string]any{"name": "g", "match_type": "event_name", "match_value": "g"}))
		h.expect(http.StatusForbidden, h.do(st, http.MethodGet, h.orgPath("/members"), nil)) // analyst role, no scope
		if l := h.expect(http.StatusOK, h.do(owner, http.MethodGet, tp, nil))["tokens"].([]any); len(l) != 1 {
			t.Errorf("service tokens = %v", l)
		}
		if l := h.expect(http.StatusOK, h.do(owner, http.MethodGet, sp, nil))["service_accounts"].([]any); len(l) < 2 {
			t.Errorf("service accounts = %v", l)
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%d", id), map[string]any{"disabled": true}))
		h.expect(http.StatusUnauthorized, h.do(st, http.MethodGet, "/api/v1/me", nil))
		// Enabling revives its tokens: a token may not (session_required), a fresh session may.
		admin := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts"), map[string]any{"name": "enabler", "role": "admin"}))
		at2 := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, h.orgPath("/service-accounts/%v/tokens", admin["id"]),
			map[string]any{"name": "enabler", "scopes": []string{"service_accounts:manage"}, "expires_in_days": 7}))
		if m := h.expect(http.StatusForbidden, h.do(c(at2["token"].(string)), http.MethodPatch, h.orgPath("/service-accounts/%d", id), map[string]any{"disabled": false})); m["type"] != "session_required" {
			t.Errorf("token enable = %v", m)
		}
		h.expect(http.StatusOK, h.do(owner, http.MethodPatch, h.orgPath("/service-accounts/%d", id), map[string]any{"disabled": false, "role": "viewer"}))
		h.expect(http.StatusOK, h.do(st, http.MethodGet, "/api/v1/me", nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodDelete, h.orgPath("/service-accounts/%d/tokens/999999", id), nil))
		h.expect(http.StatusNoContent, h.do(owner, http.MethodDelete, h.orgPath("/service-accounts/%d/tokens/%d", id, int64(tok["id"].(float64))), nil))
		h.expect(http.StatusUnauthorized, h.do(st, http.MethodGet, "/api/v1/me", nil))
		h.expect(http.StatusNoContent, h.do(owner, http.MethodDelete, h.orgPath("/service-accounts/%d", id), nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodDelete, h.orgPath("/service-accounts/%d", id), nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, h.orgPath("/service-accounts/%d/tokens", id), nil))
	})

	t.Run("audit", func(t *testing.T) {
		var n int
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(DISTINCT action) FROM audit_events`).Scan(&n); err != nil || n < 15 {
			t.Errorf("distinct audit actions = %d (%v)", n, err)
		}
	})

	t.Run("audit log viewer", func(t *testing.T) {
		ap := h.orgPath("/audit-events")
		events := func(r *httptest.ResponseRecorder) ([]map[string]any, string) {
			t.Helper()
			m := h.expect(http.StatusOK, r)
			var out []map[string]any
			for _, e := range m["events"].([]any) {
				out = append(out, e.(map[string]any))
			}
			next, _ := m["next_cursor"].(string)
			return out, next
		}
		// Events written by the IAM actions above, with actor, credential and client details.
		all, _ := events(h.do(owner, http.MethodGet, ap+"?limit=100", nil))
		seen := map[string]bool{}
		for _, e := range all {
			seen[e["action"].(string)] = true
		}
		for _, a := range []string{"member.role_changed", "member.removed", "invitation.created", "invitation.resent", "invitation.revoked",
			"service_account.created", "token.created", "token.revoked", "policy.changed", "authz.denied"} {
			if !seen[a] {
				t.Errorf("audit log lacks %s (has %v)", a, seen)
			}
		}
		if a := all[0]["actor"].(map[string]any); all[0]["occurred_at"] == "" || a["type"] == "" {
			t.Errorf("newest event = %v", all[0])
		}
		// Filters.
		inv, _ := events(h.do(owner, http.MethodGet, ap+"?action=invitation.&limit=100", nil))
		for _, e := range inv {
			if !strings.HasPrefix(e["action"].(string), "invitation.") {
				t.Errorf("action filter returned %v", e["action"])
			}
		}
		denied, _ := events(h.do(owner, http.MethodGet, ap+"?outcome=denied", nil))
		if len(denied) == 0 || denied[0]["action"] != "authz.denied" || denied[0]["details"].(map[string]any)["permission"] == nil {
			t.Errorf("denied = %v", denied)
		}
		failed, _ := events(h.do(owner, http.MethodGet, ap+"?outcome=denied,failure&limit=100", nil))
		for _, e := range failed {
			if e["outcome"] == "success" {
				t.Errorf("failures only returned %v", e)
			}
		}
		if len(failed) < len(denied) {
			t.Errorf("denied,failure = %d < denied = %d", len(failed), len(denied))
		}
		mine, _ := events(h.do(owner, http.MethodGet, ap+"?actor=OWNER@A.EXAMPLE&limit=100", nil))
		for _, e := range mine {
			if a := e["actor"].(map[string]any); a["label"] != "owner@a.example" || a["credential_type"] != "session" {
				t.Errorf("actor filter returned %v", a)
			}
		}
		if len(mine) == 0 || len(mine) == len(all) {
			t.Errorf("actor filter: %d of %d", len(mine), len(all))
		}
		future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		if none, _ := events(h.do(owner, http.MethodGet, ap+"?from="+future+"&to="+time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339), nil)); len(none) != 0 {
			t.Errorf("future range = %d events", len(none))
		}
		// Keyset pagination: pages of 3 give the same rows as one page.
		var paged []any
		cursor := ""
		for range 100 {
			page, next := events(h.do(owner, http.MethodGet, ap+"?limit=3&cursor="+cursor, nil))
			for _, e := range page {
				paged = append(paged, e["id"])
			}
			if cursor = next; next == "" {
				break
			}
		}
		if len(all) == 100 {
			t.Fatal("more than 100 events: raise the test's page size")
		}
		want := make([]any, len(all))
		for i, e := range all {
			want[i] = e["id"]
		}
		if !slices.Equal(paged, want) {
			t.Errorf("paged ids = %v, want %v", paged, want)
		}
		// Validation.
		for _, q := range []string{"?cursor=garbage", "?cursor=MTIzNDU", "?limit=101", "?limit=0", "?outcome=maybe", "?action=DROP%20TABLE",
			"?from=2026-01-01T00:00:00Z&to=2025-01-01T00:00:00Z", "?from=2024-01-01T00:00:00Z&to=2025-06-01T00:00:00Z", "?from=yesterday"} {
			if r := h.do(owner, http.MethodGet, ap+q, nil); r.Code != http.StatusUnprocessableEntity {
				t.Errorf("GET %s = %d, want 422", q, r.Code)
			}
		}
		// Who may read it: owners and admins (audit:read); other roles 403; other orgs and outsiders 404.
		_, adminS := h.member("audit-admin@a.example", authz.RoleAdmin, true)
		h.expect(http.StatusOK, h.do(adminS, http.MethodGet, ap, nil))
		for _, role := range []authz.OrgRole{authz.RoleAnalyst, authz.RoleViewer, authz.RoleMember} {
			_, s := h.member("audit-"+string(role)+"@a.example", role, true)
			for _, p := range []string{ap, ap + "/export"} {
				if m := h.expect(http.StatusForbidden, h.do(s, http.MethodGet, p, nil)); m["type"] != "forbidden" {
					t.Errorf("%s: %v", role, m)
				}
			}
		}
		h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, "/api/v1/orgs/999/audit-events", nil))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodGet, "/api/v1/orgs/999/audit-events/export", nil))
		h.expect(http.StatusUnauthorized, h.do("", http.MethodGet, ap, nil))
		// A PAT needs the audit:read scope.
		tok := h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": h.org, "name": "ro", "scopes": []string{"stats:read"}, "expires_in_days": 30}))
		if m := h.expect(http.StatusForbidden, h.do(c(tok["token"].(string)), http.MethodGet, ap, nil)); m["type"] != "insufficient_scope" {
			t.Errorf("PAT without audit:read = %v", m)
		}
		tok = h.expect(http.StatusCreated, h.do(owner, http.MethodPost, "/api/v1/me/tokens", map[string]any{"org_id": h.org, "name": "audit", "scopes": []string{"audit:read"}, "expires_in_days": 30}))
		h.expect(http.StatusOK, h.do(c(tok["token"].(string)), http.MethodGet, ap, nil))

		// CSV export: formulas neutralised.
		(&audit.Writer{Store: h.db}).Write(h.ctx, audit.Event{OrgID: h.org, ActorType: audit.ActorCLI, ActorLabel: "=HYPERLINK(\"x\")",
			Action: "member.added", TargetType: "user", TargetID: "@evil", Details: map[string]any{"token": "adkp_secretsecretsecret"}})
		r := h.do(owner, http.MethodGet, ap+"/export?action=member.", nil)
		if r.Code != http.StatusOK || !strings.HasPrefix(r.Header().Get("Content-Type"), "text/csv") ||
			!strings.Contains(r.Header().Get("Content-Disposition"), "attachment") {
			t.Fatalf("export = %d %v", r.Code, r.Header())
		}
		body := r.Body.String()
		if !strings.HasPrefix(body, "occurred_at,actor_type,") || !strings.Contains(body, `'=HYPERLINK`) || !strings.Contains(body, ",'@evil,") ||
			strings.Contains(body, "secretsecret") || strings.Contains(body, "invitation.") {
			t.Errorf("export body:\n%s", body)
		}
	})
	_ = patID
}

// TestMemberStatusAndAccountDetails covers member disable/enable, passkey rename and the /me account details.
func TestMemberStatusAndAccountDetails(t *testing.T) {
	h := newHarness(t)
	owner := h.login("owner@a.example")
	admin, adminS := h.member("admin@a.example", authz.RoleAdmin, true)
	v, viewerS := h.member("view@a.example", authz.RoleViewer, true)
	_, analystS := h.member("analyst@a.example", authz.RoleAnalyst, true)
	pat := c(h.expect(http.StatusCreated, h.do(viewerS, http.MethodPost, "/api/v1/me/tokens",
		map[string]any{"org_id": h.org, "name": "t", "scopes": []string{"stats:read"}}))["token"].(string))
	vp := h.orgPath("/members/%d", v.ID)
	disabled := func(id int64) any {
		for _, m := range h.expect(http.StatusOK, h.do(owner, http.MethodGet, h.orgPath("/members"), nil))["members"].([]any) {
			if mm := m.(map[string]any); mm["user_id"] == float64(id) {
				return mm["disabled"]
			}
		}
		return nil
	}

	t.Run("disable and enable", func(t *testing.T) {
		h.expect(http.StatusForbidden, h.do(analystS, http.MethodPatch, vp, map[string]any{"disabled": true}))
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodPatch, vp, map[string]any{"disabled": true}))
		if disabled(v.ID) != true {
			t.Error("member list does not show disabled")
		}
		h.expect(http.StatusUnauthorized, h.do(viewerS, http.MethodGet, "/api/v1/me", nil)) // sessions end
		h.expect(http.StatusUnauthorized, h.do(pat, http.MethodGet, "/api/v1/me", nil))     // tokens rejected
		h.expect(http.StatusUnauthorized, h.do("", http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "view@a.example", "password": pw}))
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodPatch, vp, map[string]any{"disabled": false}))
		if disabled(v.ID) != false {
			t.Error("member list still shows disabled")
		}
		h.expect(http.StatusOK, h.do(pat, http.MethodGet, "/api/v1/me", nil)) // enabling restores tokens
		h.login("view@a.example")
		// Combined with a role change.
		h.expect(http.StatusNoContent, h.do(adminS, http.MethodPatch, vp, map[string]any{"disabled": false, "role": "analyst"}))
		// A refused role part leaves the status as it was: it is checked before disabling commits.
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, vp, map[string]any{"disabled": true, "role": "member", "visitor_data": true}))
		if disabled(v.ID) != false {
			t.Error("a refused PATCH disabled the member anyway")
		}

		ownerID := int64(h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any)["id"].(float64))
		h.expect(http.StatusForbidden, h.do(adminS, http.MethodPatch, h.orgPath("/members/%d", ownerID), map[string]any{"disabled": true}))
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, h.orgPath("/members/%d", admin.ID), map[string]any{"disabled": true}))
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodPatch, h.orgPath("/members/999999"), map[string]any{"disabled": true}))
		h.expect(http.StatusNotFound, h.do(adminS, http.MethodPatch, fmt.Sprintf("/api/v1/orgs/999/members/%d", v.ID), map[string]any{"disabled": true}))
		if err := h.svc.SetMemberDisabled(h.ctx, authz.Principal{Kind: authz.KindSystem}, h.org, ownerID, true); !errors.Is(err, iam.ErrLastOwner) {
			t.Errorf("disabling the last active owner = %v", err)
		}

		// The status is account-wide: someone who also belongs to another org is out of reach.
		orgB, err := h.db.CreateOrg(h.ctx, "Org B")
		if err != nil {
			t.Fatal(err)
		}
		both, _ := h.member("both@a.example", authz.RoleViewer, true)
		if err := h.svc.AddMember(h.ctx, authz.Principal{Kind: authz.KindSystem}, orgB.ID, both.ID, authz.Membership{Role: authz.RoleViewer}); err != nil {
			t.Fatal(err)
		}
		if m := h.expect(http.StatusForbidden, h.do(adminS, http.MethodPatch, h.orgPath("/members/%d", both.ID), map[string]any{"disabled": true})); !strings.Contains(fmt.Sprint(m["detail"]), "another organization") {
			t.Errorf("cross-org disable = %v", m)
		}

		var n int
		if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE action IN ('member.disabled', 'member.enabled') AND target_id = $1`,
			fmt.Sprint(v.ID)).Scan(&n); err != nil || n != 3 {
			t.Errorf("member status audit events = %d (%v)", n, err)
		}
	})

	t.Run("passkey rename", func(t *testing.T) {
		k, err := h.db.AddPasskey(h.ctx, iam.Passkey{UserID: admin.ID, CredentialID: []byte("cred-1"), PublicKey: []byte{1}, Name: "Old"})
		if err != nil {
			t.Fatal(err)
		}
		kp := fmt.Sprintf("/api/v1/me/passkeys/%d", k.ID)
		if m := h.expect(http.StatusOK, h.do(adminS, http.MethodPatch, kp, map[string]any{"name": "  MacBook Touch ID "})); m["name"] != "MacBook Touch ID" || m["id"] != float64(k.ID) {
			t.Errorf("rename = %v", m)
		}
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, kp, map[string]any{"name": ""}))
		h.expect(http.StatusUnprocessableEntity, h.do(adminS, http.MethodPatch, kp, map[string]any{"name": "   "}))
		h.expect(http.StatusNotFound, h.do(owner, http.MethodPatch, kp, map[string]any{"name": "Mine"})) // someone else's
		if m := h.expect(http.StatusForbidden, h.do(pat, http.MethodPatch, kp, map[string]any{"name": "x"})); m["type"] != "session_required" {
			t.Errorf("rename with a token = %v", m)
		}
		if l := h.expect(http.StatusOK, h.do(adminS, http.MethodGet, "/api/v1/me/passkeys", nil))["passkeys"].([]any); l[0].(map[string]any)["name"] != "MacBook Touch ID" {
			t.Errorf("passkeys = %v", l)
		}
	})

	t.Run("account details in /me", func(t *testing.T) {
		u := h.expect(http.StatusOK, h.do(owner, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any)
		if ts, _ := u["created_at"].(string); ts == "" || strings.HasPrefix(ts, "0001") || u["recovery_codes_left"] != 0.0 {
			t.Errorf("me = %v", u)
		}
		secret := h.expect(http.StatusOK, h.do(owner, http.MethodPost, "/api/v1/me/totp", nil))["secret"].(string)
		s := session(h.do(owner, http.MethodPost, "/api/v1/me/totp/confirm", map[string]any{"secret": secret, "code": code(t, secret)}))
		if u := h.expect(http.StatusOK, h.do(s, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any); u["recovery_codes_left"] != 10.0 {
			t.Errorf("recovery codes left = %v", u["recovery_codes_left"])
		}
		if u := h.expect(http.StatusOK, h.do(pat, http.MethodGet, "/api/v1/me", nil))["user"].(map[string]any); u["recovery_codes_left"] != nil || u["created_at"] == nil {
			t.Errorf("me with a token = %v", u)
		}
	})
}

// TestPasswordPoW: after 10 failed passwords for the account from other addresses, login and forgot answer 428
// pow_required with a challenge, bits and the localized detail (audited as denied); a solved pow is accepted.
func TestPasswordPoW(t *testing.T) {
	h := newHarness(t)
	for i := range iam.PoWFreeFailures { // one guess per address: the per-address limits never trigger
		from := iam.Client{IP: netip.AddrFrom4([4]byte{198, 18, 0, byte(i)})}
		if _, err := h.svc.LoginPassword(h.ctx, "owner@a.example", "wrong password, long enough", from, ""); !errors.Is(err, iam.ErrInvalidCredentials) {
			t.Fatalf("failure %d: %v", i, err)
		}
	}
	required := func(r *httptest.ResponseRecorder) string {
		t.Helper()
		m := h.expect(http.StatusPreconditionRequired, r)
		ch, _ := m["challenge"].(string)
		bits, _ := m["bits"].(float64)
		if m["type"] != "pow_required" || ch == "" || bits < 1 {
			t.Fatalf("pow_required problem = %v", m)
		}
		for i := 0; ; i++ { // the hashcash the web client computes (pow.ts)
			pow := ch + ":" + strconv.Itoa(i)
			sum := sha256.Sum256([]byte(pow))
			if z := new(big.Int).SetBytes(sum[:]).BitLen(); 256-z >= int(bits) {
				return pow
			}
		}
	}
	de := "Accept-Language: de"
	m := h.expect(http.StatusPreconditionRequired, h.api.Do(http.MethodPost, "/api/v1/auth/login", de, map[string]any{"email": "owner@a.example", "password": pw}))
	if d, _ := m["detail"].(string); !strings.HasPrefix(d, "Zu viele fehlgeschlagene Anmeldungen") {
		t.Errorf("German detail = %q", d)
	}
	var denied int
	if err := h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM audit_events WHERE action = 'auth.login' AND outcome = 'denied' AND actor_label = 'owner@a.example'`).Scan(&denied); err != nil || denied != 1 {
		t.Errorf("denied login audit events = %d (%v)", denied, err)
	}

	forgot := map[string]any{"email": "owner@a.example"}
	forgot["pow"] = required(h.do("", http.MethodPost, "/api/v1/auth/password/forgot", forgot))
	h.expect(http.StatusAccepted, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", forgot))
	h.expect(http.StatusPreconditionRequired, h.do("", http.MethodPost, "/api/v1/auth/password/forgot", forgot)) // single use

	login := map[string]any{"email": "owner@a.example", "password": pw}
	login["pow"] = required(h.do("", http.MethodPost, "/api/v1/auth/login", login))
	h.expect(http.StatusOK, h.do("", http.MethodPost, "/api/v1/auth/login", login))
	h.login("owner@a.example") // a success resets the counter
}
