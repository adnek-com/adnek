package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
)

type fakeVerifier struct{}

func (fakeVerifier) VerifyToken(_ context.Context, tok string) (authz.Principal, error) {
	switch tok {
	case "good":
		return authz.Principal{Kind: authz.KindServiceAccount, OrgID: 1, Cred: authz.Credential{Type: authz.CredServiceToken}}, nil
	case "broken":
		return authz.Principal{}, errors.New("db down")
	case "suspended":
		return authz.Principal{}, iam.ErrAgentUnsupervised
	case "elsewhere":
		return authz.Principal{}, iam.ErrNetworkNotAllowed
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

func (fakeVerifier) AuthenticateSession(_ context.Context, cookie string) (authz.Principal, iam.Session, error) {
	if cookie == "sess" {
		return authz.Principal{Kind: authz.KindUser, UserID: 7, Cred: authz.Credential{Type: authz.CredSession, ID: 3}}, iam.Session{ID: 3}, nil
	}
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

func TestAuthenticate(t *testing.T) {
	a := New(fakeVerifier{}, nil)
	req := func(header, cookie string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		if header != "" {
			r.Header.Set("Authorization", header)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
		}
		return r
	}
	for _, tc := range []struct {
		name, header, cookie string
		cookies              bool
		wantErr              error
		wantUser             int64
	}{
		{name: "none", cookies: true, wantErr: ErrNoCredential},
		{name: "bearer", header: "Bearer good"},
		{name: "bearer lower-case scheme", header: "bearer good"},
		{name: "unknown bearer", header: "Bearer nope", wantErr: iam.ErrUnauthenticated},
		{name: "basic", header: "Basic Z29vZA==", wantErr: iam.ErrUnauthenticated},
		{name: "cookie", cookie: "sess", cookies: true, wantUser: 7},
		{name: "cookie not accepted here", cookie: "sess", cookies: false, wantErr: ErrNoCredential},
		{name: "header wins over cookie", header: "Bearer nope", cookie: "sess", cookies: true, wantErr: iam.ErrUnauthenticated},
		{name: "bad cookie", cookie: "x", cookies: true, wantErr: iam.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, sess, err := a.Authenticate(req(tc.header, tc.cookie), tc.cookies)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err == nil && p.UserID != tc.wantUser {
				t.Errorf("user = %d, want %d", p.UserID, tc.wantUser)
			}
			if (sess != nil) != (tc.cookie != "" && err == nil) {
				t.Errorf("session = %v", sess)
			}
		})
	}
	if _, _, err := a.Authenticate(req("Bearer broken", ""), false); err == nil || errors.Is(err, iam.ErrUnauthenticated) {
		t.Errorf("lookup failure = %v, want a non-401 error", err)
	}
}

func TestInvalidBearerRateLimit(t *testing.T) {
	a := New(fakeVerifier{}, nil)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer nope")
	for range 100 {
		if _, _, err := a.Authenticate(r, false); !errors.Is(err, iam.ErrUnauthenticated) {
			t.Fatal(err)
		}
	}
	var rl *iam.RateLimitError
	if _, _, err := a.Authenticate(r, false); !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("101st invalid token: %v, want rate limit", err)
	}
	r.Header.Set("Authorization", "Bearer good") // the whole address is throttled, valid tokens included
	if _, _, err := a.Authenticate(r, false); !errors.As(err, &rl) {
		t.Fatalf("after limit: %v", err)
	}
}

// A suspended agent's token, or one used from outside its allowed networks, is valid, so refusing it does not count
// towards the invalid-token limit.
func TestSuspendedAgentNotRateLimited(t *testing.T) {
	for tok, want := range map[string]error{"suspended": iam.ErrAgentUnsupervised, "elsewhere": iam.ErrNetworkNotAllowed} {
		a := New(fakeVerifier{}, nil)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		for range 101 {
			if _, _, err := a.Authenticate(r, false); !errors.Is(err, want) {
				t.Fatalf("%s: %v", tok, err)
			}
		}
	}
}

func TestClientIPAndUA(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.1.2.3:4567"
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 10.9.9.9")
	if got := ClientIP(r, trusted); got != netip.MustParseAddr("198.51.100.7") {
		t.Errorf("ClientIP behind proxy = %v", got)
	}
	r.RemoteAddr = "203.0.113.1:1"
	if got := ClientIP(r, trusted); got != netip.MustParseAddr("203.0.113.1") {
		t.Errorf("ClientIP untrusted = %v (X-Forwarded-For must be ignored)", got)
	}
	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0"
	if got := UAFamily(ua); got != "Edge / Windows" {
		t.Errorf("UAFamily = %q", got)
	}
	c := SessionCookie("v", ClearSessionCookie().Expires)
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Errorf("cookie flags %+v", c)
	}
}

type fakeOAuth struct{}

func (fakeOAuth) MCPResource() string { return "https://a.example/mcp" }
func (fakeOAuth) APIResource() string { return "https://a.example/api/v1" }
func (fakeOAuth) VerifyToken(_ context.Context, tok, resource string) (authz.Principal, error) {
	if tok == "adko_mcp" && resource == "https://a.example/mcp" {
		return authz.Principal{Kind: authz.KindUser, UserID: 9, Cred: authz.Credential{Type: authz.CredOAuth}}, nil
	}
	return authz.Principal{}, iam.ErrUnauthenticated
}

// TestOAuthDispatch: adko_ tokens go to the authorization server with the endpoint's resource (audience binding).
func TestOAuthDispatch(t *testing.T) {
	r := func(path string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer adko_mcp")
		return req
	}
	if _, _, err := New(fakeVerifier{}, nil).Authenticate(r("/mcp"), false); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Errorf("OAuth off: err = %v", err)
	}
	a := New(fakeVerifier{}, nil)
	a.OAuth = fakeOAuth{}
	if p, _, err := a.Authenticate(r("/mcp"), false); err != nil || p.UserID != 9 {
		t.Errorf("/mcp = %+v, %v", p, err)
	}
	if _, _, err := a.Authenticate(r("/api/v1/sites"), true); !errors.Is(err, iam.ErrUnauthenticated) {
		t.Errorf("/mcp token at /api/v1: err = %v", err)
	}
	if p, _, err := a.Authenticate(r("/api/v1/me"), true); err == nil {
		t.Errorf("accepted %+v", p)
	}
}

func TestRequestHost(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, tc := range []struct{ remote, host, xfh, want string }{
		{"203.0.113.1:5000", "Analytics.Example.ORG.:443", "", "analytics.example.org"},
		{"203.0.113.1:5000", "analytics.example.org", "admin.example.com", "analytics.example.org"}, // untrusted peer: XFH ignored
		{"10.1.2.3:5000", "adnek:8080", "analytics.example.org", "analytics.example.org"},
		// EDGE-6: the value the nearest (trusted) proxy wrote is the last; earlier ones may come from the client.
		{"10.1.2.3:5000", "adnek:8080", "admin.example.com, analytics.example.org", "analytics.example.org"},
		{"10.1.2.3:5000", "analytics.example.org", "", "analytics.example.org"},
		{"203.0.113.1:5000", "[::1]:8080", "", "::1"},
		{"203.0.113.1:5000", "127.0.0.1", "", "127.0.0.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr, r.Host = tc.remote, tc.host
		if tc.xfh != "" {
			r.Header.Set("X-Forwarded-Host", tc.xfh)
		}
		if got := RequestHost(r, trusted); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc, got, tc.want)
		}
	}
}

// EDGE-4: a proxy in front that is not in ADNEK_TRUSTED_PROXIES is reported once (all clients share its address).
func TestUntrustedProxyWarning(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	warnUntrustedProxy = sync.Once{}
	for _, remote := range []string{"203.0.113.9:1", "172.18.0.2:1", "172.18.0.2:1"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", "198.51.100.7")
		if got := ClientIP(r, nil); got.String() != remote[:len(remote)-2] {
			t.Errorf("ClientIP = %s", got)
		}
	}
	if n := strings.Count(buf.String(), "ADNEK_TRUSTED_PROXIES"); n != 1 {
		t.Errorf("%d warnings, want 1: %s", n, buf.String())
	}
	if strings.Contains(buf.String(), "198.51.100.7") || strings.Contains(buf.String(), "172.18.0.2") {
		t.Error("the warning logs an address")
	}
}
